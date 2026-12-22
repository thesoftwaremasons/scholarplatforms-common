// Package openbao loads a service's secrets from OpenBao when it starts.
//
// Load copies the secrets a service asks for into its environment variables, so the
// service's existing configuration code picks them up. It finds OpenBao like this:
//
//   - On Kubernetes, set BAO_ADDR and BAO_K8S_ROLE. The pod's service account logs in.
//   - On a developer's computer, scripts/openbao/Initialize-OpenBao.ps1 in the main
//     repository creates a login file, which Load finds by itself.
//   - With neither, Load does nothing. That suits CI, and clusters where something
//     else, such as External Secrets Operator, already sets the variables.
package openbao

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	mount          = "scholar"
	requestTimeout = 5 * time.Second
	kubernetesJWT  = "/var/run/secrets/kubernetes.io/serviceaccount/token"
)

// Variables so tests can shorten them.
var (
	startupWait = 60 * time.Second
	retryDelay  = 2 * time.Second
)

// Secrets maps an environment variable to the secret that fills it, written as
// "path/NAME". For example, "DB_PASSWORD": "shared/APP_POSTGRES_PASSWORD".
type Secrets map[string]string

type client struct {
	address   string
	loginPath string
	loginBody map[string]string
	http      *http.Client
}

// errNotReady marks failures that can clear up while OpenBao is still starting.
var errNotReady = errors.New("OpenBao is not ready")

// Load fetches the wanted secrets and sets them as environment variables. A variable
// that already has a value is left alone. It returns an error if OpenBao is configured
// but a secret cannot be read, so that a service never starts half configured.
func Load(ctx context.Context, wanted Secrets) error {
	c, err := newClient()
	if err != nil {
		return fmt.Errorf("openbao: %w", err)
	}
	if c == nil {
		return nil
	}

	byPath := map[string]map[string]string{} // path -> variable -> secret name
	for variable, reference := range wanted {
		if os.Getenv(variable) != "" {
			continue
		}
		slash := strings.LastIndex(reference, "/")
		if slash <= 0 || slash == len(reference)-1 {
			return fmt.Errorf("openbao: %s must be written as path/NAME, not %q", variable, reference)
		}
		path := reference[:slash]
		if byPath[path] == nil {
			byPath[path] = map[string]string{}
		}
		byPath[path][variable] = reference[slash+1:]
	}
	if len(byPath) == 0 {
		return nil
	}

	token, err := c.loginWhenReady(ctx)
	if err != nil {
		return fmt.Errorf("openbao: log in at %s: %w", c.address, err)
	}

	values := map[string]string{}
	var missing []string
	for path, variables := range byPath {
		stored, err := c.read(ctx, token, path)
		if err != nil {
			return fmt.Errorf("openbao: read %s/%s: %w", mount, path, err)
		}
		for variable, name := range variables {
			if value, ok := stored[name].(string); ok && value != "" {
				values[variable] = value
			} else {
				missing = append(missing, path+"/"+name)
			}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("openbao: not stored yet: %s", strings.Join(missing, ", "))
	}

	names := make([]string, 0, len(values))
	for variable, value := range values {
		if err := os.Setenv(variable, value); err != nil {
			return fmt.Errorf("openbao: set %s: %w", variable, err)
		}
		names = append(names, variable)
	}
	sort.Strings(names)
	log.Printf("openbao: loaded %s", strings.Join(names, ", "))
	return nil
}

func newClient() (*client, error) {
	c := &client{
		address: os.Getenv("BAO_ADDR"),
		http:    &http.Client{Timeout: requestTimeout},
	}

	if role := os.Getenv("BAO_K8S_ROLE"); role != "" {
		if c.address == "" {
			return nil, errors.New("BAO_K8S_ROLE is set but BAO_ADDR is not")
		}
		jwt, err := os.ReadFile(kubernetesJWT)
		if err != nil {
			return nil, fmt.Errorf("read the pod's service account token: %w", err)
		}
		c.loginPath = "auth/kubernetes/login"
		c.loginBody = map[string]string{"role": role, "jwt": strings.TrimSpace(string(jwt))}
		return c, nil
	}

	path, chosen := os.LookupEnv("BAO_LOGIN_FILE")
	if !chosen {
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil, nil // No home folder, so there is no login file either.
		}
		path = filepath.Join(dir, "scholarplatforms", "openbao", "services.json")
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && !chosen {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read login file: %w", err)
	}
	var login struct {
		Address  string `json:"address"`
		RoleID   string `json:"role_id"`
		SecretID string `json:"secret_id"`
	}
	if err := json.Unmarshal(data, &login); err != nil {
		return nil, fmt.Errorf("login file %s is not valid JSON: %w", path, err)
	}
	if c.address == "" {
		c.address = login.Address
	}
	if c.address == "" || login.RoleID == "" || login.SecretID == "" {
		return nil, fmt.Errorf("login file %s is incomplete", path)
	}
	c.loginPath = "auth/approle/login"
	c.loginBody = map[string]string{"role_id": login.RoleID, "secret_id": login.SecretID}
	return c, nil
}

// loginWhenReady keeps trying for a while, because after a restart the services can
// start before OpenBao does.
func (c *client) loginWhenReady(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, startupWait)
	defer cancel()
	for {
		token, err := c.login(ctx)
		if err == nil || !errors.Is(err, errNotReady) {
			return token, err
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("%w (is Docker running, and the scholar-openbao container started?)", err)
		case <-time.After(retryDelay):
		}
	}
}

func (c *client) login(ctx context.Context) (string, error) {
	var response struct {
		Auth struct {
			ClientToken string `json:"client_token"`
		} `json:"auth"`
	}
	if err := c.do(ctx, http.MethodPost, c.loginPath, "", c.loginBody, &response); err != nil {
		return "", err
	}
	if response.Auth.ClientToken == "" {
		return "", errors.New("the login response has no token")
	}
	return response.Auth.ClientToken, nil
}

func (c *client) read(ctx context.Context, token, path string) (map[string]any, error) {
	var response struct {
		Data struct {
			Data map[string]any `json:"data"`
		} `json:"data"`
	}
	err := c.do(ctx, http.MethodGet, mount+"/data/"+path, token, nil, &response)
	return response.Data.Data, err
}

func (c *client) do(ctx context.Context, method, path, token string, body, result any) error {
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.address, "/")+"/v1/"+path, payload)
	if err != nil {
		return err
	}
	if token != "" {
		request.Header.Set("X-Vault-Token", token)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("%w: %v", errNotReady, err)
	}
	defer response.Body.Close()

	switch {
	case response.StatusCode == http.StatusOK:
		return json.NewDecoder(response.Body).Decode(result)
	case response.StatusCode == http.StatusNotFound:
		return errors.New("nothing is stored there yet")
	case response.StatusCode >= http.StatusInternalServerError:
		return fmt.Errorf("%w: it answered %s", errNotReady, response.Status)
	default:
		// The body is left out of the error, so nothing from it can reach a log.
		return fmt.Errorf("it answered %s", response.Status)
	}
}
