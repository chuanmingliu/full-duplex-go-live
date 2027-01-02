package duplex

import "strings"

// A provider may stream an internal DSML block as ordinary text. Never
// interpret it as a call or try to find the end of its untrusted arguments.
// Suppress only the suffix of this response, leaving the next reply independent.
type dsmlGuard struct {
	pending string
	blocked bool
}

func (g *dsmlGuard) push(text string, final bool) string {
	if g.blocked {
		return ""
	}
	if g.pending != "" {
		text = g.pending + text
		g.pending = ""
	}
	for start := 0; start < len(text); {
		i := strings.IndexByte(text[start:], '<')
		if i < 0 {
			break
		}
		start += i + 1
		marker := strings.TrimPrefix(text[start:], "/")
		for _, prefix := range []string{"｜DSML", "｜｜DSML", "|DSML", "||DSML"} {
			n := min(len(marker), len(prefix))
			if !strings.EqualFold(marker[:n], prefix[:n]) {
				continue
			}
			// Withhold only a possible tag prefix. A literal comparison
			// sign or a rejected candidate remains ordinary speech.
			if len(marker) < len(prefix) {
				if !final {
					g.pending = text[start-1:]
					return text[:start-1]
				}
				if !strings.ContainsAny(marker, "Dd") {
					continue
				}
			}
			g.blocked = true
			return text[:start-1]
		}
	}
	return text
}
