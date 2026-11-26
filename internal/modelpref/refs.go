package modelpref

import "strings"

// Occ locates a match in the original document. Line is one-based.
type Occ struct {
	Offset        int
	Line          int
	InFrontmatter bool
	Length        int
}

// FindRefs locates case-sensitive, whole-token matches in document order.
func FindRefs(data []byte, needle string) []Occ {
	if needle == "" {
		return nil
	}
	ls := splitLines(data)
	fm, err := findFrontmatter(ls)
	var out []Occ
	offset := 0
	for i, l := range ls {
		// Treat an unterminated opening block as frontmatter, so a caller
		// cannot accidentally edit it as prose instead of validating it.
		inFM := err != nil || (fm.exists && i > fm.openIdx && i < fm.closeIdx)
		for start := 0; start < len(l.text); {
			j := strings.Index(l.text[start:], needle)
			if j < 0 {
				break
			}
			j += start
			end := j + len(needle)
			if (j == 0 || !refTokenByte(l.text[j-1])) &&
				(end == len(l.text) || (!refTokenByte(l.text[end]) && l.text[end] != '#')) {
				out = append(out, Occ{offset + j, i + 1, inFM, len(needle)})
				start = end
			} else {
				start = j + 1
			}
		}
		offset += len(l.text) + len(l.eol)
	}
	return out
}

func refTokenByte(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' ||
		b == '.' || b == '_' || b == '/' || b == '-'
}

// ReplaceRefs splices sorted, non-overlapping matches from FindRefs into data.
func ReplaceRefs(data []byte, occs []Occ, newRef string) []byte {
	if len(occs) == 0 {
		return data
	}
	var out []byte
	start := 0
	for _, o := range occs {
		out = append(out, data[start:o.Offset]...)
		out = append(out, newRef...)
		start = o.Offset + o.Length
	}
	return append(out, data[start:]...)
}

// ModelOccurrence locates the top-level model scalar, excluding its quotes.
// It applies the same frontmatter checks as ModelOf and Render.
func ModelOccurrence(data []byte) (Occ, bool, error) {
	ls := splitLines(data)
	fm, err := findFrontmatter(ls)
	if err != nil {
		return Occ{}, false, err
	}
	keys, err := scanModelKey(ls, fm)
	if err != nil || len(keys) == 0 {
		return Occ{}, false, err
	}
	k := keys[0]
	offset := len(k.prefix)
	for _, l := range ls[:k.idx] {
		offset += len(l.text) + len(l.eol)
	}
	scalar := unquote(k.scalar)
	if len(scalar) != len(k.scalar) {
		offset++
	}
	return Occ{offset, k.idx + 1, true, len(scalar)}, true, nil
}
