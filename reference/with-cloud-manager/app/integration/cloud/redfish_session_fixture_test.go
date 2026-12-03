package cloudtest

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const fixtureSessionCollection = "/redfish/v1/SessionService/Sessions"
const fixtureSessionHeader = "X-Auth-Token"

type fixtureRedfishSession struct{ user, path string }

func withRedfishSessionFixture(t *testing.T, next http.HandlerFunc, password string, requireSession bool) http.HandlerFunc {
	t.Helper()
	var mu sync.Mutex
	var opened, closed int
	active := make(map[string]fixtureRedfishSession)
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		if opened == 0 || opened != closed || len(active) != 0 {
			t.Errorf("Redfish session lifecycle: opened=%d closed=%d active=%d", opened, closed, len(active))
		}
	})
	return func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get(fixtureSessionHeader)
		if r.URL.Path == fixtureSessionCollection && r.Method == http.MethodPost {
			var body map[string]string
			if r.Header.Get("Authorization") != "" || token != "" || json.NewDecoder(r.Body).Decode(&body) != nil ||
				body["Password"] != password || (body["UserName"] != "user" && body["UserName"] != "reader") {
				t.Error("incorrect Redfish login credentials")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			mu.Lock()
			opened++
			path := fixtureSessionCollection + "/" + strconv.Itoa(opened)
			token = rand.Text()
			active[token] = fixtureRedfishSession{user: body["UserName"], path: path}
			mu.Unlock()
			w.Header().Set(fixtureSessionHeader, token)
			w.Header().Set("Location", path)
			w.WriteHeader(http.StatusCreated)
			return
		}
		if r.URL.Path == "/redfish/v1/" || (token == "" && !requireSession) {
			next(w, r)
			return
		}
		mu.Lock()
		session, exists := active[token]
		logout := r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, fixtureSessionCollection+"/")
		valid := exists && r.Header.Get("Authorization") == "" && (!logout || r.URL.Path == session.path)
		if valid && logout {
			delete(active, token)
			closed++
		}
		mu.Unlock()
		if !valid {
			t.Error("invalid Redfish session credential or logout target")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if logout {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		r.SetBasicAuth(session.user, password)
		next(w, r)
	}
}
