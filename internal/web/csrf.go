package web

import (
	"net/http"
	"strings"
)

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
