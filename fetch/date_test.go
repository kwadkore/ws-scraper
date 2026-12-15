package fetch

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
)

func TestParseReleaseDates(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"slash with weekday", "2023/10/27(Fri) 発売", "2023-10-27"},
		{"slash unpadded", "2027/1/15", "2027-01-15"},
		{"kanji halfwidth weekday", "2026年8月7日(金)", "2026-08-07"},
		{"kanji fullwidth weekday", "2019年3月16日（土）", "2019-03-16"},
		{"english spelled month", "June 16, 2023", "2023-06-16"},
		{"english abbreviated", "Jun. 16, 2023", "2023-06-16"},
		{"english zero padded day", "September 04, 2015", "2015-09-04"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var got time.Time
			switch {
			case strings.Contains(tt.raw, "年") || strings.Contains(tt.raw, "/"):
				got = parseJapaneseReleaseDate(tt.raw)
			default:
				got = parseEnglishReleaseDate(tt.raw)
			}
			if dateFromTime(got) != Date(tt.want) {
				t.Fatalf("got %q, want %q", dateFromTime(got), tt.want)
			}
		})
	}
}

func TestParseEnglishPromoReleaseDate(t *testing.T) {
	// 1798761600 is 2027-01-01 UTC. The visible two-digit year agrees, and a
	// zero timestamp falls through to the visible day/month/year.
	html := `
<table>
  <tr><th>Card No.</th><th>Distribution</th><th>Release Date</th></tr>
  <tr><td>A</td><td>Pack</td><td><span style="display:none;">1798761600 </span>01 ⁄ 01 ⁄ 27</td></tr>
  <tr><td>B</td><td>Pack</td><td><span style="display:none;">0 </span>6 ⁄ 12 ⁄ 2024</td></tr>
  <tr><td>C</td><td>Pack</td><td>18 / 04 / 2025</td></tr>
  <tr><td>D</td><td>Pack</td><td>8 / 19 / 2021</td></tr>
  <tr><td>E</td><td>Pack</td><td>Released</td></tr>
  <tr><td>F</td><td>Pack</td><td></td></tr>
</table>`
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	doc.Find("tr").Each(func(_ int, row *goquery.Selection) {
		cells := row.Find("td")
		if cells.Length() == 0 {
			return
		}
		got = append(got, string(dateFromTime(parseEnglishPromoReleaseDate(cells.Eq(2)))))
	})
	want := []string{"2027-01-01", "2024-12-06", "2025-04-18", "2021-08-19", "", ""}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("dates = %#v, want %#v", got, want)
	}
}

func TestJapaneseDocumentReleaseDateBothLayouts(t *testing.T) {
	oldPage := `<p class="release"><strong>2023/10/27(Fri) 発売</strong></p>`
	newPage := `<dl class="products__specLists"><dt>発売日</dt><dd>2026年8月7日(金)</dd></dl>`
	for _, tt := range []struct{ html, want string }{
		{oldPage, "2023-10-27"},
		{newPage, "2026-08-07"},
	} {
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(tt.html))
		if err != nil {
			t.Fatal(err)
		}
		if got := dateFromTime(japaneseDocumentReleaseDate(doc)); got != Date(tt.want) {
			t.Fatalf("%s: got %q, want %q", tt.html, got, tt.want)
		}
	}
}

func TestCardDateJSONOmitsUnknown(t *testing.T) {
	raw, err := json.Marshal(Card{
		CardNumber:           "ATLA/WX04-001",
		ExpansionReleaseDate: "2023-06-16",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	if !strings.Contains(got, `"expansionReleaseDate":"2023-06-16"`) {
		t.Fatalf("missing expansion date: %s", got)
	}
	if strings.Contains(got, `"releaseDate"`) {
		t.Fatalf("unknown card date should be omitted: %s", got)
	}
}
