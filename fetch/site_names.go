package fetch

import (
	"strings"

	"golang.org/x/net/html"
)

// cleanSiteName turns an expansion or listing name that the Japanese site
// stores as an HTML fragment into plain text. Some names link the product they
// came from, break across lines, correct a date with struck-out text, or append
// a note such as "※大会では使用できません" (not tournament legal):
//
//	2021年<s>6月度</s><font color="crimson">5月度</font>ショップ大会 参加賞
//	劇場サンプリング<br />※サンプリングは終了しました。
//
// The result keeps only the text a reader would take as the name: tags are
// removed (a link keeps its text), entities are decoded, line breaks become
// spaces, and struck-out text and notes are dropped. A "<" that doesn't open a
// tag stays, so a title such as "<物語>シリーズ" is unchanged.
//
// Only use it for names. Card names print struck-out text on purpose, so
// dropping it there would lose part of the name.
func cleanSiteName(raw string) string {
	if name := siteNameText(raw, true); name != "" {
		return name
	}
	// The whole name is struck out or a note. Keeping all of its text is
	// better than losing the name.
	return siteNameText(raw, false)
}

// siteNameText returns the text of an HTML fragment on one line. When
// readable is set, it leaves out struck-out text and notes: text in a yellow
// <font> (the Japanese promo listing's note color), and each line's text from
// "※" (the mark that starts a note) onward.
func siteNameText(raw string, readable bool) string {
	var (
		parts     []string
		line      strings.Builder
		struckOut int
		// fonts records, for each open <font>, whether it marks a note.
		fonts []bool
	)
	inNote := func() bool {
		for _, note := range fonts {
			if note {
				return true
			}
		}
		return false
	}
	endLine := func() {
		// A newline in the source also ends a line, in case the site renders
		// one as a break.
		for _, text := range strings.Split(line.String(), "\n") {
			if readable {
				text, _, _ = strings.Cut(text, "※")
			}
			if text = normalizeSpace(text); text != "" {
				parts = append(parts, text)
			}
		}
		line.Reset()
	}

	// Next returns ErrorToken only at the end of the input, since a
	// strings.Reader can't fail. Like a browser, the tokenizer drops a tag
	// left unfinished at the end.
	z := html.NewTokenizer(strings.NewReader(raw))
	for tt := z.Next(); tt != html.ErrorToken; tt = z.Next() {
		token := z.Token()
		switch tt {
		case html.TextToken:
			if !readable || (struckOut == 0 && !inNote()) {
				line.WriteString(token.Data)
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			switch token.Data {
			case "br":
				endLine()
			case "del", "s", "strike":
				if tt == html.StartTagToken {
					struckOut++
				}
			case "font":
				if tt == html.StartTagToken {
					fonts = append(fonts, isNoteFont(token))
				}
			}
		case html.EndTagToken:
			switch token.Data {
			case "br":
				// The site writes </br> for a line break, and browsers treat
				// it as <br>.
				endLine()
			case "del", "s", "strike":
				if struckOut > 0 {
					struckOut--
				}
			case "font":
				if len(fonts) > 0 {
					fonts = fonts[:len(fonts)-1]
				}
			}
		}
	}
	endLine()
	return strings.Join(parts, " ")
}

// isNoteFont reports whether a <font> tag colors its text as a note.
func isNoteFont(token html.Token) bool {
	for _, attr := range token.Attr {
		if attr.Key == "color" && strings.EqualFold(strings.TrimSpace(attr.Val), "yellow") {
			return true
		}
	}
	return false
}
