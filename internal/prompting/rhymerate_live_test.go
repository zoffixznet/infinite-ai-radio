//go:build live

package prompting

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"iar/internal/prosody"
)

// TestRhymeRateLive counts, in the English sheets of a sheets.jsonl that
// TestVarietyLive wrote, the line pairs scribe requires to rhyme (a
// chorus's lines 1-2 and 3-4, a verse's lines 2 and 4; a chorus repeat
// counts once) and how many of them rhyme by the same dictionary test
// the writer uses, plus how many line endings the dictionary does not
// know. It reads a file and calls no model:
//
//	IAR_RATE_SHEETS=/tmp/iar-scratch/variety/run/sheets.jsonl \
//	go test -tags live -run TestRhymeRateLive -v ./internal/prompting/
func TestRhymeRateLive(t *testing.T) {
	path := os.Getenv("IAR_RATE_SHEETS")
	if path == "" {
		t.Skip("IAR_RATE_SHEETS not set")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	pairs, hit, unknown, ends, sheets := 0, 0, 0, 0, 0
	for sc.Scan() {
		var s struct{ Language, Lyrics string }
		if json.Unmarshal(sc.Bytes(), &s) != nil || !strings.HasPrefix(strings.ToLower(s.Language), "en") {
			continue
		}
		sheets++
		seen := map[string]bool{}
		var kind string
		var lines []string
		flush := func() {
			key := kind + "|" + strings.Join(lines, "\n")
			if len(lines) >= 4 && !seen[key] {
				seen[key] = true
				var ps [][2]int
				if strings.HasPrefix(kind, "chorus") {
					ps = [][2]int{{0, 1}, {2, 3}}
				} else if strings.HasPrefix(kind, "verse") {
					ps = [][2]int{{1, 3}}
				}
				for _, p := range ps {
					a, b := prosody.EndWord(lines[p[0]]), prosody.EndWord(lines[p[1]])
					pairs++
					if a != "" && b != "" && a != b && prosody.Rhymes(a, b) {
						hit++
					}
				}
				for _, l := range lines {
					ends++
					if e := prosody.EndWord(l); e == "" || !prosody.Known(e) {
						unknown++
					}
				}
			}
			lines = nil
		}
		for _, l := range strings.Split(s.Lyrics, "\n") {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "[") {
				flush()
				kind = strings.ToLower(strings.Trim(l, "[]"))
				continue
			}
			if l != "" {
				lines = append(lines, l)
			}
		}
		flush()
	}
	t.Logf("RATE sheets=%d required_pairs=%d rhyming=%d line_ends=%d not_in_dictionary=%d", sheets, pairs, hit, ends, unknown)
}
