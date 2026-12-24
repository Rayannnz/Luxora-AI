package secrets

import (
	"bytes"
	"testing"
)

func TestSealAndOpen(t *testing.T) {
	box, err := New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal([]byte("refresh-token"), "firm:a:gmail")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("refresh-token")) {
		t.Fatal("the sealed value contains the plaintext")
	}

	got, err := box.Open(sealed, "firm:a:gmail")
	if err != nil || string(got) != "refresh-token" {
		t.Fatalf("Open = %q, %v", got, err)
	}
	if _, err := box.Open(sealed, "firm:b:gmail"); err == nil {
		t.Fatal("a value sealed for one firm opened under another firm's binding")
	}

	sealed[len(sealed)-1] ^= 1
	if _, err := box.Open(sealed, "firm:a:gmail"); err == nil {
		t.Fatal("a damaged value opened")
	}

	other, _ := New(bytes.Repeat([]byte{8}, 32))
	sealed[len(sealed)-1] ^= 1
	if _, err := other.Open(sealed, "firm:a:gmail"); err == nil {
		t.Fatal("a value opened with the wrong key")
	}
	if _, err := New([]byte("short")); err == nil {
		t.Fatal("a short key was accepted")
	}
}
