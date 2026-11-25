package web

import (
	"net/http"
	"slices"
	"strings"
)

// allowedHost rejects requests whose Host header is not in the allowlist, which
// defeats DNS-rebinding. An empty list disables the check.
func allowedHost(hosts []string, next http.Handler) http.Handler {
	if len(hosts) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains(hosts, r.Host) {
			http.Error(w, "unexpected Host header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin rejects POSTs whose Origin (or, failing that, Referer) is not this server.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			want := "http://" + r.Host
			ok := false
			if origin := r.Header.Get("Origin"); origin != "" {
				ok = origin == want
			} else if ref := r.Header.Get("Referer"); ref != "" {
				ok = ref == want || strings.HasPrefix(ref, want+"/")
			}
			if !ok {
				http.Error(w, "cross-origin request rejected", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
