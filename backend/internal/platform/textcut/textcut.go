// Package textcut shortens strings for storage and prompts without cutting a
// UTF-8 rune in half: Cyrillic prose cut mid-rune is stored as mojibake.
package textcut

// Runes returns at most n runes of s.
func Runes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
