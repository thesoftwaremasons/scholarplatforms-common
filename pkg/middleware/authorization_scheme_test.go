package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGatewayHeaderClaimsAuthorizesSlugRoleForSchemeSubmit(t *testing.T) {
	DefaultPermissionsClient = nil
	called := false
	handler := GatewayHeaderClaims()(RequirePermission("academics:scheme:submit")(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })))
	req := httptest.NewRequest(http.MethodPost, "/syllabus/id/submit", nil)
	req.Header.Set("X-Gateway-Service", "scholarplatforms-apigateway")
	req.Header.Set("X-User-ID", "teacher-1")
	req.Header.Set("X-School-ID", "school-1")
	req.Header.Set("X-User-Role", "subject_teacher")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !called {
		t.Fatalf("status=%d called=%v", res.Code, called)
	}
}

func TestGatewayHeaderClaimsIgnoresUntrustedIdentityHeaders(t *testing.T) {
	DefaultPermissionsClient = nil
	handler := GatewayHeaderClaims()(RequirePermission("academics:scheme:submit")(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	req := httptest.NewRequest(http.MethodPost, "/syllabus/id/submit", nil)
	req.Header.Set("X-User-ID", "forged-user")
	req.Header.Set("X-User-Role", "super_admin")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d, want %d", res.Code, http.StatusUnauthorized)
	}
}

func TestTeacherCanReadButCannotWriteCanonicalAcademicResources(t *testing.T) {
	DefaultPermissionsClient = nil

	for _, permission := range []string{
		"academics:subjects:read",
		"academics:timetable:read",
		"academics:grading:read",
	} {
		t.Run(permission, func(t *testing.T) {
			called := false
			handler := GatewayHeaderClaims()(RequirePermission(permission)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })))
			req := trustedGatewayRequest(http.MethodGet, "subject_teacher")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusOK || !called {
				t.Fatalf("permission=%s status=%d called=%v", permission, res.Code, called)
			}
		})
	}

	for _, permission := range []string{
		"academics:subjects:write",
		"academics:timetable:write",
	} {
		t.Run(permission, func(t *testing.T) {
			handler := GatewayHeaderClaims()(RequirePermission(permission)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
			req := trustedGatewayRequest(http.MethodPost, "subject_teacher")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusForbidden {
				t.Fatalf("permission=%s status=%d, want %d", permission, res.Code, http.StatusForbidden)
			}
		})
	}
}

func TestAcademicCoordinatorCanWriteCanonicalAcademicResources(t *testing.T) {
	DefaultPermissionsClient = nil
	for _, permission := range []string{
		"academics:subjects:write",
		"academics:timetable:write",
	} {
		t.Run(permission, func(t *testing.T) {
			called := false
			handler := GatewayHeaderClaims()(RequirePermission(permission)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })))
			req := trustedGatewayRequest(http.MethodPost, "stage_coordinator")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusOK || !called {
				t.Fatalf("permission=%s status=%d called=%v", permission, res.Code, called)
			}
		})
	}
}

func TestTeacherCannotUseAdministrativeImportOrCMSPermissions(t *testing.T) {
	DefaultPermissionsClient = nil
	for _, permission := range []string{
		"students:import",
		"cms:pages:read",
		"cms:pages:write",
		"cms:posts:write",
		"cms:posts:delete",
	} {
		t.Run(permission, func(t *testing.T) {
			handler := GatewayHeaderClaims()(RequirePermission(permission)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, trustedGatewayRequest(http.MethodPost, "subject_teacher"))
			if res.Code != http.StatusForbidden {
				t.Fatalf("permission=%s status=%d, want %d", permission, res.Code, http.StatusForbidden)
			}
		})
	}
}

func TestAdministrativeRolesRetainImportAndCMSPermissions(t *testing.T) {
	DefaultPermissionsClient = nil
	tests := []struct {
		role       string
		permission string
	}{
		{role: "school_admin", permission: "students:import"},
		{role: "registrar", permission: "students:import"},
		{role: "school_admin", permission: "cms:pages:write"},
		{role: "campus_admin", permission: "cms:posts:write"},
	}
	for _, test := range tests {
		t.Run(test.role+"/"+test.permission, func(t *testing.T) {
			called := false
			handler := GatewayHeaderClaims()(RequirePermission(test.permission)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })))
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, trustedGatewayRequest(http.MethodPost, test.role))
			if res.Code != http.StatusOK || !called {
				t.Fatalf("permission=%s role=%s status=%d called=%v", test.permission, test.role, res.Code, called)
			}
		})
	}
}

func TestTeacherAIPermissionsSeparateTeachingFromSetup(t *testing.T) {
	DefaultPermissionsClient = nil

	for _, permission := range []string{
		"academics:assignments:write",
		"academics:assignments:grade",
		"academics:grading:write",
		"academics:curriculum:coverage:read",
	} {
		t.Run("allow/"+permission, func(t *testing.T) {
			called := false
			handler := GatewayHeaderClaims()(RequirePermission(permission)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })))
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, trustedGatewayRequest(http.MethodPost, "subject_teacher"))
			if res.Code != http.StatusOK || !called {
				t.Fatalf("permission=%s status=%d called=%v", permission, res.Code, called)
			}
		})
	}

	for _, permission := range []string{
		"academics:classes:write",
		"academics:subjects:write",
		"academics:timetable:write",
		"academics:curriculum:write",
		"academics:academic_year:write",
	} {
		t.Run("deny/"+permission, func(t *testing.T) {
			handler := GatewayHeaderClaims()(RequirePermission(permission)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, trustedGatewayRequest(http.MethodPost, "subject_teacher"))
			if res.Code != http.StatusForbidden {
				t.Fatalf("permission=%s status=%d, want %d", permission, res.Code, http.StatusForbidden)
			}
		})
	}
}

func TestStudentCanSubmitOnlyOwnAssignmentWorkflow(t *testing.T) {
	DefaultPermissionsClient = nil
	allowed := GatewayHeaderClaims()(RequirePermission("academics:assignments:submit")(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	allowedResponse := httptest.NewRecorder()
	allowed.ServeHTTP(allowedResponse, trustedGatewayRequest(http.MethodPost, "student"))
	if allowedResponse.Code != http.StatusOK {
		t.Fatalf("student submit status = %d, want %d", allowedResponse.Code, http.StatusOK)
	}

	denied := GatewayHeaderClaims()(RequirePermission("academics:assignments:submit")(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	deniedResponse := httptest.NewRecorder()
	denied.ServeHTTP(deniedResponse, trustedGatewayRequest(http.MethodPost, "subject_teacher"))
	if deniedResponse.Code != http.StatusForbidden {
		t.Fatalf("teacher submit status = %d, want %d", deniedResponse.Code, http.StatusForbidden)
	}
}

func TestTeacherCanReadCalendarButCannotAdministerEnrollmentOrAcademicYear(t *testing.T) {
	DefaultPermissionsClient = nil

	for _, permission := range []string{
		"academics:timetable:read",
		"academics:assignments:read",
		"academics:reports:read",
		"students:read",
	} {
		t.Run("allow/"+permission, func(t *testing.T) {
			called := false
			handler := GatewayHeaderClaims()(RequirePermission(permission)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })))
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, trustedGatewayRequest(http.MethodGet, "class_teacher"))
			if res.Code != http.StatusOK || !called {
				t.Fatalf("permission=%s status=%d called=%v", permission, res.Code, called)
			}
		})
	}

	for _, permission := range []string{
		"students:write",
		"students:import",
		"academics:academic_year:write",
		"academics:grading:approve",
		"academics:reports:publish",
	} {
		t.Run("deny/"+permission, func(t *testing.T) {
			handler := GatewayHeaderClaims()(RequirePermission(permission)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, trustedGatewayRequest(http.MethodPost, "class_teacher"))
			if res.Code != http.StatusForbidden {
				t.Fatalf("permission=%s status=%d, want %d", permission, res.Code, http.StatusForbidden)
			}
		})
	}
}

func trustedGatewayRequest(method, role string) *http.Request {
	req := httptest.NewRequest(method, "/academic-resource", nil)
	req.Header.Set("X-Gateway-Service", "scholarplatforms-apigateway")
	req.Header.Set("X-User-ID", "user-1")
	req.Header.Set("X-School-ID", "school-1")
	req.Header.Set("X-User-Role", role)
	return req
}
