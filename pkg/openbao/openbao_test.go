package openbao

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeOpenBao(t *testing.T, notReady int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/approle/login":
			if notReady > 0 {
				notReady--
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["role_id"] != "known" || body["secret_id"] != "known" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"auth":{"client_token":"token"}}`))
		case "/v1/scholar/data/shared":
			if r.Header.Get("X-Vault-Token") != "token" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"data":{"COLOUR":"from-bao","OTHER":"x"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func useLogin(t *testing.T, address, secretID string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "services.json")
	data, _ := json.Marshal(map[string]string{"address": address, "role_id": "known", "secret_id": secretID})
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BAO_LOGIN_FILE", file)
	t.Setenv("BAO_ADDR", "")
	t.Setenv("BAO_K8S_ROLE", "")
	oldWait, oldDelay := startupWait, retryDelay
	startupWait, retryDelay = 200*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { startupWait, retryDelay = oldWait, oldDelay })
}

func TestLoadSetsVariablesUnderTheServicesOwnNames(t *testing.T) {
	useLogin(t, fakeOpenBao(t, 0).URL, "known")
	t.Setenv("TEST_COLOUR", "")
	if err := Load(context.Background(), Secrets{"TEST_COLOUR": "shared/COLOUR"}); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("TEST_COLOUR"); got != "from-bao" {
		t.Fatalf("TEST_COLOUR = %q", got)
	}
}

func TestLoadKeepsAValueThatIsAlreadySet(t *testing.T) {
	useLogin(t, "http://127.0.0.1:1", "known") // Unreachable: it must not even be asked.
	t.Setenv("TEST_COLOUR", "from-environment")
	if err := Load(context.Background(), Secrets{"TEST_COLOUR": "shared/COLOUR"}); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("TEST_COLOUR"); got != "from-environment" {
		t.Fatalf("TEST_COLOUR = %q", got)
	}
}

func TestLoadWaitsWhileOpenBaoStarts(t *testing.T) {
	useLogin(t, fakeOpenBao(t, 3).URL, "known")
	t.Setenv("TEST_COLOUR", "")
	if err := Load(context.Background(), Secrets{"TEST_COLOUR": "shared/COLOUR"}); err != nil {
		t.Fatal(err)
	}
}

func TestLoadFailsClearly(t *testing.T) {
	tests := map[string]struct {
		secretID, reference, want string
		unreachable               bool
	}{
		"missing secret":  {secretID: "known", reference: "shared/NOPE", want: "not stored yet: shared/NOPE"},
		"missing path":    {secretID: "known", reference: "nowhere/X", want: "nothing is stored there yet"},
		"wrong login":     {secretID: "unknown", reference: "shared/COLOUR", want: "log in"},
		"bad reference":   {secretID: "known", reference: "COLOUR", want: "path/NAME"},
		"OpenBao is down": {secretID: "known", reference: "shared/COLOUR", want: "is Docker running", unreachable: true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			address := "http://127.0.0.1:1"
			if !test.unreachable {
				address = fakeOpenBao(t, 0).URL
			}
			useLogin(t, address, test.secretID)
			t.Setenv("TEST_COLOUR", "")
			err := Load(context.Background(), Secrets{"TEST_COLOUR": test.reference})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want an error containing %q", err, test.want)
			}
			if os.Getenv("TEST_COLOUR") != "" {
				t.Fatal("TEST_COLOUR was set despite the error")
			}
		})
	}
}

func TestLoadDoesNothingWhenOpenBaoIsNotConfigured(t *testing.T) {
	useLogin(t, "", "")
	os.Unsetenv("BAO_LOGIN_FILE") // t.Setenv in useLogin restores it afterwards.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AppData", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TEST_COLOUR", "")
	if err := Load(context.Background(), Secrets{"TEST_COLOUR": "shared/COLOUR"}); err != nil {
		t.Fatal(err)
	}
}
