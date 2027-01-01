package dialect

import (
	"strings"
	"testing"
)

func TestJSONPathIndexOfIsStrict(t *testing.T) {
	for segment, want := range map[string]uint64{
		"[0]": 0, "[7]": 7, "[18446744073709551615]": 18446744073709551615,
	} {
		n, ok := JSONPathIndexOf(segment)
		if !ok || n != want {
			t.Errorf("JSONPathIndexOf(%q) = %d, %v; want %d, true", segment, n, ok, want)
		}
		if got := JSONPathIndex(want); got != segment {
			t.Errorf("JSONPathIndex(%d) = %q; want %q", want, got, segment)
		}
	}
	for _, segment := range []string{
		"[0]') OR 1=1 --", "[0]') IS NULL OR 1=1 -- ]", "[00]", "[01]", "[+0]", "[-1]", "[ 0]", "[0 ]",
		"[]", "[", "0", "[0x1]", "[1e3]", "[18446744073709551616]", "a[0]", "[0]a", "[0][1]",
	} {
		if n, ok := JSONPathIndexOf(segment); ok {
			t.Errorf("JSONPathIndexOf(%q) = %d, true; want not an index", segment, n)
		}
	}
}

func TestIsJSONPathKey(t *testing.T) {
	for _, key := range []string{"a", "_", "a1", "A_b_9", "_0"} {
		if !IsJSONPathKey(key) {
			t.Errorf("IsJSONPathKey(%q) = false", key)
		}
	}
	for _, key := range []string{"", "0abc", "1'--", "[0]", "a'b", "a\"b", "a]b", "a$b", "a.b", "a\\b", "a`b", "a\nb", "a b", "é"} {
		if IsJSONPathKey(key) {
			t.Errorf("IsJSONPathKey(%q) = true", key)
		}
	}
}

// TestWriteJSONPathStringWritesIndexFromNumber: an index step is written from
// its number and every other segment goes through escape, so no text of a
// segment that is not exactly an index step is written unescaped.
func TestWriteJSONPathStringWritesIndexFromNumber(t *testing.T) {
	var w strings.Builder
	WriteJSONPathString(&w, []string{"rows", "[0]", "[0]') OR 1=1 --", "[+1]", "b"}, func(s string) string {
		return "<" + s + ">"
	})
	want := ".<rows>[0].<[0]') OR 1=1 -->.<[+1]>.<b>"
	if w.String() != want {
		t.Errorf("WriteJSONPathString = %q; want %q", w.String(), want)
	}
}
