package kernel

import "testing"

func TestLangFromAccept(t *testing.T) {
	for in, want := range map[string]string{"": "en", "de": "de", "de-DE,de;q=0.9,en;q=0.8": "de", "en-US,de;q=0.5": "en", "fr, de": "de", "fr": "en", " DE-at ; q=1": "de"} {
		if got := LangFromAccept(in); got != want {
			t.Errorf("LangFromAccept(%q) = %s, want %s", in, got, want)
		}
	}
}
