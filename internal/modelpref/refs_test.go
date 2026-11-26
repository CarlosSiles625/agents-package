package modelpref

import (
	"reflect"
	"strings"
	"testing"
)

func TestWorktreeFindRefs(t *testing.T) {
	const needle = "provider/model"
	header := "---\r\nmodel: '" + needle + "' # keep\r\n---\r\n"
	body := "\t`" + needle + "` and " + needle + "#high and x/" + needle +
		" and " + needle + "-suffix and " + needle + ".suffix\r\nend"
	raw := []byte(header + body)
	want := []Occ{{len("---\r\nmodel: '"), 2, true, len(needle)}, {len(header) + 2, 4, false, len(needle)}}
	hits := FindRefs(raw, needle)
	if !reflect.DeepEqual(hits, want) {
		t.Fatalf("matches = %+v, want %+v", hits, want)
	}
	key, has, err := ModelOccurrence(raw)
	if err != nil || !has || key != want[0] {
		t.Fatalf("model occurrence = %+v, %v, %v", key, has, err)
	}
	expected := strings.Replace(header, needle, "new/ref#high", 1) + strings.Replace(body, needle, "new/ref#high", 1)
	if got := string(ReplaceRefs(raw, hits, "new/ref#high")); got != expected {
		t.Fatalf("splice = %q, want %q", got, expected)
	}
}
