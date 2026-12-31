package ai

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"luxora/backend/internal/core"
)

// On an installation shared by several firms, the endpoint an administrator types in must
// not be a way to reach the server's own network.
func TestSharedInstallationRefusesPrivateAddresses(t *testing.T) {
	shared := Options{}
	settings := func(endpoint string) core.AISettings {
		return core.AISettings{Provider: core.AILocal, Endpoint: endpoint, Model: "m", TimeoutSeconds: 2}
	}
	for _, endpoint := range []string{
		"http://ai.example.com/v1",       // not https
		"https://127.0.0.1:11434/v1",     // this machine
		"https://localhost/v1",           //
		"https://api.localhost/v1",       //
		"https://169.254.169.254/latest", // where hosting companies keep a machine's credentials
		"https://10.0.0.8/v1",
		"https://[::1]/v1",
		"https://[::ffff:10.0.0.8]/v1",
		"https://100.100.100.200/v1",
		"https://[64:ff9b::a9fe:a9fe]/v1", // 169.254.169.254 written as an IPv6 address
		"https://0.0.0.0/v1",
	} {
		if _, err := New(settings(endpoint), core.Secret{}, shared); !errors.Is(err, ErrNotConfigured) {
			t.Errorf("%s: got %v, want ErrNotConfigured", endpoint, err)
		}
	}
	// Not a plain address: refused everywhere.
	for _, endpoint := range []string{"https://user:pass@ai.example.com/v1", "https://ai.example.com/v1?x=1", "https://ai.example.com/v1#x"} {
		for _, options := range []Options{shared, onThisMachine} {
			if _, err := New(settings(endpoint), core.Secret{}, options); !errors.Is(err, ErrNotConfigured) {
				t.Errorf("%s: got %v, want ErrNotConfigured", endpoint, err)
			}
		}
	}

	// A name is accepted, because what it resolves to is not known yet...
	client, err := New(settings("https://ai.example.com/v1"), core.Secret{}, shared)
	if err != nil {
		t.Fatal(err)
	}
	// ...and a connection to a private address is refused at the moment it is made.
	transport := client.(*httpClient).http.Transport.(*http.Transport)
	if transport.Proxy != nil {
		t.Error("a proxy would hide the provider's address from the check")
	}
	for _, address := range []string{"127.0.0.1:9", "[::1]:9", "10.1.2.3:9", "169.254.169.254:80"} {
		if _, err := transport.DialContext(t.Context(), "tcp", address); !errors.Is(err, errPrivateAddress) {
			t.Errorf("dialling %s: got %v", address, err)
		}
	}
	// The call reports it as a settings problem, not as an outage worth retrying.
	guarded := &httpClient{url: "https://127.0.0.1:9/v1/chat/completions", model: "m", timeout: 2 * time.Second, http: &http.Client{Transport: guardedTransport}}
	if _, err := guarded.Complete(t.Context(), plainRequest); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("a call to a private address: got %v", err)
	}

	for address, private := range map[string]bool{
		"8.8.8.8": false, "2606:4700::1111": false, "64:ff9b::808:808": false,
		"172.16.0.1": true, "192.168.1.1": true, "0.1.2.3": true, "224.0.0.1": true, "255.255.255.255": true,
		"fe80::1": true, "fd00::1": true, "ff02::1": true, "::": true,
	} {
		if got := privateAddress(netip.MustParseAddr(address)); got != private {
			t.Errorf("%s: private = %t, want %t", address, got, private)
		}
	}

	// A firm's own installation may use a model on its own machine.
	if _, err := New(settings("http://127.0.0.1:11434/v1"), core.Secret{}, onThisMachine); err != nil {
		t.Errorf("a local model on a firm's own installation: %v", err)
	}
}

// A name whose address turns out to be inside the server's own network is a mistake in the settings for
// the list of models too. "Try again later" would send the administrator looking for an outage.
func TestAListOfModelsFromAPrivateAddress(t *testing.T) {
	real := guardedTransport
	t.Cleanup(func() { guardedTransport = real })
	guardedTransport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return real.DialContext(ctx, network, "127.0.0.1:9") // what the name resolves to
	}}
	models, err := ListModels(t.Context(), core.AISettings{Provider: core.AILocal, Endpoint: "https://ai.example.com/v1"}, core.NewSecret(testKey), Options{})
	if !errors.Is(err, ErrNotConfigured) || errors.Is(err, ErrUnavailable) || models != nil {
		t.Errorf("got %v, %v", models, err)
	}
}

// A message with hidden or unread text is never put in front of the model.
func TestUncertainMessagesAreNotSentToTheModel(t *testing.T) {
	client, fake := start(t)
	hidden := msg("o2", "The survey was sent.")
	hidden.BodyUncertain = true
	if _, _, err := AnalyzeFollowUp(t.Context(), client, 8000, followUp(hidden)); !errors.Is(err, ErrNeedsPerson) {
		t.Errorf("follow-up: got %v", err)
	}
	reply := replyInput()
	reply.Thread.Messages[1].BodyUncertain = true
	if _, _, err := DraftReply(t.Context(), client, 8000, reply); !errors.Is(err, ErrNeedsPerson) {
		t.Errorf("reply: got %v", err)
	}
	if len(fake.Requests()) != 0 {
		t.Error("a request was sent")
	}

	// The firm's own message is the firm's own text.
	own := followUp()
	own.Thread.Messages[2].BodyUncertain = true
	if _, _, err := AnalyzeFollowUp(t.Context(), client, 8000, own); err != nil {
		t.Errorf("the firm's own message: %v", err)
	}
}

func TestTextRulesCatchAddressesWrittenWithoutHTTP(t *testing.T) {
	rules := textRules{}
	for _, bad := range []string{
		"Please confirm the figures at evil.example/pay today.",
		"The details are on payments.evil.example now.",
		"Please use ｅｖｉｌ．ｅｘａｍｐｌｅ for the upload.",
		"Please use evil。example for the upload.",
		"Please use ftp://files.evil.example for it.",
		"Please send it through xn--e1afmkfd.xn--p1ai today.",
	} {
		if err := rules.check(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for _, good := range []string{
		"Could you send it by 5 p.m. on Jan. 4, e.g. by courier?",
		"We are following up on the U.S. tax form and rider no. 2.",
		"Please send the payoff letter and the survey... we are waiting.",
		"Has Mr. J. Pike, Esq. signed the 1.5 page rider?",
	} {
		if err := rules.check(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
}
