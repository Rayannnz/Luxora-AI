package clio_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
)

// The contacts of a matter are two requests. Without the second the matter's own client is
// missing, and an incomplete list would replace a complete one in our copy.
func TestContactsWithoutTheClientAreNotGiven(t *testing.T) {
	client := answering(t, core.SystemClock{}, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/matters.json") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":7,"name":"Dana Pike","relationship":{"description":"Seller Attorney"}}]}`)
	})
	contacts, err := client.RelatedContacts(context.Background(), "9101")
	var status *clio.StatusError
	if !errors.As(err, &status) || status.Code != 500 || contacts != nil {
		t.Errorf("got %+v, %v", contacts, err)
	}
}

// stoppedBody is an answer whose first part has arrived when the program stops.
type stoppedBody struct {
	first io.Reader
	stop  context.CancelFunc
}

func (b stoppedBody) Read(p []byte) (int, error) {
	if n, _ := b.first.Read(p); n > 0 {
		return n, nil
	}
	b.stop()
	return 0, errors.New("the connection was closed")
}

func (stoppedBody) Close() error { return nil }

// The program stops while an answer is still arriving. That is not Clio's fault, and not an
// answer.
func TestAnAnswerThatIsCutOffByStopping(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	client := must[*clio.API](t)(clio.New(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: stoppedBody{strings.NewReader(`{"data":{"id":9101,`), stop}, Request: r}, nil
	})}, "https://clio.example.com", core.SystemClock{}))
	if _, err := client.Task(ctx, "9201"); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "clio: ") {
		t.Errorf("got %v, want the end of the program", err)
	}
}
