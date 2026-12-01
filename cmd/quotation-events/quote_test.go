package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPendingQuotation(t *testing.T) {
	for _, compare := range []bool{false, true} {
		t.Run(fmt.Sprint("comparison=", compare), func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			next := make(chan struct{})
			crm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var env struct {
					Arguments struct {
						Config  map[string]int
						Configs []map[string]int
					}
				}
				json.NewDecoder(r.Body).Decode(&env)
				if env.Arguments.Config["liability"] == 200 {
					close(entered)
					<-release
				}
				if compare && len(env.Arguments.Configs) > 0 {
					if len(env.Arguments.Configs) != 2 || env.Arguments.Configs[0]["liability"] != 200 || env.Arguments.Configs[1]["liability"] != 300 {
						t.Error("lost comparison option")
					}
					close(next)
					fmt.Fprint(w, `{"variants":[200,300]}`)
					return
				}
				fmt.Fprintf(w, `{"price":%d}`, env.Arguments.Config["liability"])
			}))
			defer crm.Close()
			b := newBridge("", crm.URL, "token")
			server := httptest.NewServer(b.routes())
			b.local = server.URL
			defer server.Close()
			request := func(arg string) chan string {
				out := make(chan string, 1)
				go func() {
					code, data, err := b.post(context.Background(), b.local+"/api/tools/quote", []byte(`{"tool":"quote_total","session":"test","arguments":`+arg+`}`), map[string]string{"Authorization": "Bearer token"})
					out <- fmt.Sprintf("%d %s %v", code, data, err)
				}()
				return out
			}
			first := request(`{"config":{"liability":200}}`)
			<-entered
			arg := `{"config":{"liability":300}}`
			if compare {
				arg = `{"configs":[{"liability":300}]}`
			}
			second := request(arg)
			if compare {
				<-next
				select {
				case <-second:
					t.Error("early comparison")
				case <-time.After(30 * time.Millisecond):
				}
			}
			if got := <-first; got != "409 quotation superseded\n <nil>" {
				t.Errorf("first: %s", got)
			}
			if !compare {
				if got := <-second; got != `200 {"price":300} <nil>` {
					t.Error(got)
				}
			}
			close(release)
			if compare {
				if got := <-second; got != `200 {"variants":[200,300]} <nil>` {
					t.Error(got)
				}
			}
			deadline := time.Now().Add(time.Second)
			for {
				b.mu.Lock()
				accepted := 0
				for _, s := range b.byID {
					for _, j := range s.jobs {
						if j.delivered {
							accepted++
						}
					}
				}
				b.mu.Unlock()
				if accepted == 2 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("missing callbacks")
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}
