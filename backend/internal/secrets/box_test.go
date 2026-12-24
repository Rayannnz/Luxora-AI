package secrets

import (
	"bytes"
	"strings"
	"testing"
)

func TestKeyLength(t *testing.T) {
	// 16 and 24 bytes are good AES keys, but this product promises AES-256.
	for length, ok := range map[int]bool{0: false, 16: false, 24: false, 31: false, 32: true, 33: false, 64: false} {
		if box, err := New(make([]byte, length)); (err == nil) != ok || (box != nil) != ok {
			t.Errorf("a key of %d bytes: %v", length, err)
		}
	}
}

func TestSealedValues(t *testing.T) {
	box, err := New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	const secret, binding = "PRIVATE refresh token", "firm:a:integration:b:tokens"
	seal := func(text string) []byte {
		t.Helper()
		sealed, err := box.Seal([]byte(text), binding)
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	// Two connections with the same token do not look the same in the database.
	one, two := seal(secret), seal(secret)
	if bytes.Equal(one, two) || bytes.Equal(one[:12], two[:12]) {
		t.Error("the same value sealed twice gives the same bytes or starts with the same nonce")
	}
	if got, err := box.Open(seal(""), binding); err != nil || len(got) != 0 {
		t.Errorf("an empty value: %q, %v", got, err)
	}

	refused := func(what string, sealed []byte) {
		t.Helper()
		got, err := box.Open(sealed, binding)
		if err == nil || got != nil {
			t.Errorf("%s: opened as %q", what, got)
		} else if strings.Contains(err.Error(), "PRIVATE") {
			t.Errorf("%s: the error holds the value", what)
		}
	}
	// One changed bit anywhere: in the nonce, the text or the seal.
	for i := range one {
		damaged := bytes.Clone(one)
		damaged[i] ^= 0x80
		refused("a changed byte", damaged)
	}
	for _, length := range []int{0, 1, 11, 12, 13, 27, len(one) - 1} {
		refused("cut short", one[:length])
	}
	refused("made longer", append(bytes.Clone(one), 0))
	refused("the start of one and the rest of the other", append(bytes.Clone(one[:12]), two[12:]...))
	if got, err := box.Open(one, binding); err != nil || string(got) != secret {
		t.Errorf("untouched: %q, %v", got, err)
	}
}
