package gmail

import "testing"

// DECISIONS 4.2: a sender is verified by the From domain itself or by a parent of it. Whoever owns a
// domain that only ends in the same letters proves nothing, and neither does a value with two DMARC
// verdicts, because Gmail writes one.
func TestAProofIsForTheDomainItself(t *testing.T) {
	const domain = "pike-law.example"
	for value, want := range map[string]bool{
		"mx.google.com; dkim=pass header.i=@pike-law.example":                                                                                    true,
		"mx.google.com; dkim=pass header.i=@law.example":                                                                                         false,
		"mx.google.com; spf=pass smtp.mailfrom=someone@law.example":                                                                              false,
		"mx.google.com; dkim=pass header.i=@evil-pike-law.example":                                                                               false,
		"mx.google.com; dkim=pass header.i=@office.pike-law.example":                                                                             false, // a child does not speak for its parent
		"mx.google.com; dkim=pass header.i=@pike-law.example; dmarc=pass header.from=pike-law.example; dmarc=fail header.from=pike-law.example":  false,
		"mx.google.com; dkim=pass header.i=@pike-law.example; dmarc=none header.from=pike-law.example; dmarc=none header.from=other-law.example": false,
	} {
		if got := gmailVouchesFor(value, domain); got != want {
			t.Errorf("%s: %t, want %t", value, got, want)
		}
	}
}
