package api

import (
	"mime"
	"net"
	"net/http"
	"slices"
	"strings"
)

// guard refuses requests that did not come from the web app's server. A browser is never meant
// to call the API, but any page open in one can send requests to an address the browser can
// reach, such as localhost on a developer's machine.
func (s *Server) guard(next http.Handler) http.Handler {
	// A browser says in Sec-Fetch-Site and Origin that another site made it send a request. The
	// web app's server sends neither.
	crossSite := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if crossSite.Check(r) != nil {
			writeError(w, http.StatusForbidden, "cross_site", "This request came from another site and was refused.")
			return
		}
		// A site can point its own name at this machine. The browser then treats the API as part of
		// that site, but it still sends the site's name.
		if s.devLogin() && !isThisMachine(r.Host) && !slices.ContainsFunc(s.Config.DevLoginHosts, func(name string) bool {
			return strings.EqualFold(name, hostName(r.Host))
		}) {
			writeError(w, http.StatusForbidden, "wrong_host", "With the development login, the API answers only at localhost.")
			return
		}
		// A page can send a form or plain text to another site without asking it first, but not JSON.
		// The length is -1 when it is not known.
		if r.ContentLength != 0 {
			// Nor can it set a header of its own, and that is what lets a form with files through.
			kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if withFiles := kind == formWithFiles && r.Header.Get(filesHeader) != ""; err != nil || kind != "application/json" && !withFiles {
				writeError(w, http.StatusUnsupportedMediaType, "not_json", "The request could not be read. Reload the page and try again.")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// A request with files is a form (multipart/form-data), which any page could send. The web app's
// server adds this header to it, and a browser asks the API's leave before it lets a page do so.
const (
	formWithFiles = "multipart/form-data"
	filesHeader   = "X-Lexora-Files"
)

func hostName(host string) string {
	if name, _, err := net.SplitHostPort(host); err == nil {
		return name
	}
	return host
}

func isThisMachine(host string) bool {
	host = hostName(host)
	return strings.EqualFold(host, "localhost") || host == "127.0.0.1"
}
