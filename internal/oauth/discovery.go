package oauth

import (
	"net/http"

	"github.com/Delogon/deskdb/internal/authz"
)

// scopesSupported are the OAuth scopes: the capability keys an app may be
// given (contracts section 7). manage is never offered.
var scopesSupported = []string{
	string(authz.CapRead), string(authz.CapRecords), string(authz.CapSchema),
	string(authz.CapDelete), string(authz.CapPersonal),
}

// serverMetadata answers the authorization server metadata (RFC 8414), with
// the issuer identification of RFC 9207 and the client ID metadata document
// support of the MCP authorization specification.
func (s *Server) serverMetadata(w http.ResponseWriter, r *http.Request) {
	if !getOnly(w, r) {
		return
	}
	writeDiscovery(w, s.asMetadata())
}

func (s *Server) asMetadata() map[string]any {
	return map[string]any{
		"issuer":                                         s.issuer,
		"authorization_endpoint":                         s.issuer + PathAuthorize,
		"token_endpoint":                                 s.issuer + PathToken,
		"registration_endpoint":                          s.issuer + PathRegister,
		"revocation_endpoint":                            s.issuer + PathRevoke,
		"scopes_supported":                               scopesSupported,
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"revocation_endpoint_auth_methods_supported":     []string{"none"},
		"code_challenge_methods_supported":               []string{"S256"},
		"authorization_response_iss_parameter_supported": true,
		"client_id_metadata_document_supported":          true,
	}
}

// resourceMetadata answers the protected resource metadata of /mcp (RFC
// 9728), at the path-inserted address and at the root.
func (s *Server) resourceMetadata(w http.ResponseWriter, r *http.Request) {
	if !getOnly(w, r) {
		return
	}
	writeDiscovery(w, s.prMetadata())
}

func (s *Server) prMetadata() map[string]any {
	return map[string]any{
		"resource":                 s.resource,
		"authorization_servers":    []string{s.issuer},
		"scopes_supported":         scopesSupported,
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "DeskDB",
	}
}

func getOnly(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	writeOAuthError(w, &oauthError{http.StatusMethodNotAllowed, "invalid_request", "Use GET."})
	return false
}

// writeDiscovery sends a public document that any origin may read.
func writeDiscovery(w http.ResponseWriter, doc map[string]any) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	writeJSON(w, http.StatusOK, doc)
}
