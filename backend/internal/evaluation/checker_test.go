package evaluation_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// The queue can run a job twice at the same time, for example after a worker that was taken for dead.
// A case that both asked is counted once, and every case is asked.
func TestACaseThatTwoJobsAskedCountsOnce(t *testing.T) {
	w := newWorld(t)
	var asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 1 { // meanwhile the other job saved its answer to the same case
			w.exec(t, "update ai_evaluations set answered = 1, passed = 1")
		}
		w.model.ServeHTTP(rw, r)
	}))
	t.Cleanup(server.Close)
	w.exec(t, "update firms set ai_endpoint = $1", server.URL+"/v1")
	w.mustStart(t)
	w.work(t)
	w.WaitForJobs(t)
	if got := w.latest(t); got.Status != "finished" || got.Answered != got.Total || int(asked.Load()) != got.Total {
		t.Errorf("%d cases asked: %+v; want each of the %d asked and counted once", asked.Load(), got, got.Total)
	}
}
