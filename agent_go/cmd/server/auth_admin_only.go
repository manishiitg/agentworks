package server

import (
	"log"
	"os"
	"strings"
)

// AUTH_ADMIN_ONLY_PROVIDERS names sign-in providers only administrators may use (comma-separated, e.g.
// "supabase-google"). Everyone else signs in through the other providers, so on a server whose company sign-in
// decides access (OIDC with a required group) leaving the group really locks a person out, while an owner
// without a company address keeps a way in. Decision 2026-12-12, #7299.
func providerAdminOnly(name string) bool {
	for _, p := range strings.Split(os.Getenv("AUTH_ADMIN_ONLY_PROVIDERS"), ",") {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" && p == strings.ToLower(name) {
			return true
		}
	}
	return false
}

// adminOnlySignInRefused reports whether this sign-in must be refused because its provider is admins-only and
// the account it resolves to is not an administrator. rec is the account the sign-in resolves to (nil when it has
// none yet); a configured administrator (ADMIN_USERS) bootstrapping their first record passes. It logs the
// refusal.
func adminOnlySignInRefused(provider string, rec *UserRecord, email string) bool {
	if !providerAdminOnly(provider) {
		return false
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if (rec != nil && roleForRecord(rec) == UserRoleAdmin) || (rec == nil && email != "" && adminUsernamesFromEnv()[email]) {
		return false
	}
	log.Printf("[AUTH] event=login_refused provider=%s reason=admin_only has_account=%t email_domain=%s", provider, rec != nil, emailDomain(email))
	return true
}

// adminOnlyRefusalMessage points the person to a sign-in they may use.
func adminOnlyRefusalMessage() string {
	for _, p := range GetEnabledProviders() {
		if providerAdminOnly(p.Name()) {
			continue
		}
		if labeled, ok := p.(interface{ DisplayLabel() string }); ok && labeled.DisplayLabel() != "" {
			return "This sign-in is only for administrators. Use " + labeled.DisplayLabel() + " instead."
		}
	}
	return "This sign-in is only for administrators. Use your company sign-in instead."
}
