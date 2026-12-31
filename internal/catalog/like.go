package catalog

// MatchLIKE matches text against a SQL LIKE pattern where '%' matches any
// sequence of zero or more runes, '_' matches any single rune, and '\' escapes
// the next rune (including '\%', '\_', and '\\').
func MatchLIKE(pattern, text string) bool {
	type token struct {
		wildcard byte // '%', '_', or 0 for literal
		lit      rune
	}
	var toks []token
	pr := []rune(pattern)
	for i := 0; i < len(pr); i++ {
		switch pr[i] {
		case '\\':
			if i+1 < len(pr) {
				i++
				toks = append(toks, token{lit: pr[i]})
			} else {
				toks = append(toks, token{lit: '\\'})
			}
		case '%':
			// Collapse consecutive '%' wildcards.
			if len(toks) == 0 || toks[len(toks)-1].wildcard != '%' {
				toks = append(toks, token{wildcard: '%'})
			}
		case '_':
			toks = append(toks, token{wildcard: '_'})
		default:
			toks = append(toks, token{lit: pr[i]})
		}
	}

	tr := []rune(text)
	// DP over pattern tokens and text runes: O(len(toks)*len(tr)), zero backtracking.
	prev := make([]bool, len(tr)+1)
	curr := make([]bool, len(tr)+1)
	prev[0] = true
	for _, tk := range toks {
		clear(curr)
		switch tk.wildcard {
		case '%':
			seen := false
			for j := 0; j <= len(tr); j++ {
				if prev[j] {
					seen = true
				}
				curr[j] = seen
			}
		case '_':
			for j := 1; j <= len(tr); j++ {
				curr[j] = prev[j-1]
			}
		default:
			for j := 1; j <= len(tr); j++ {
				if prev[j-1] && tr[j-1] == tk.lit {
					curr[j] = true
				}
			}
		}
		prev, curr = curr, prev
	}
	return prev[len(tr)]
}
