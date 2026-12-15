package fetch

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/PuerkitoBio/goquery"
)

// Date is a calendar day, written as YYYY-MM-DD. The zero value is empty and
// means the date is unknown.
type Date string

func (d Date) IsZero() bool {
	return d == ""
}

func dateFromTime(t time.Time) Date {
	if t.IsZero() {
		return ""
	}
	return Date(t.UTC().Format("2006-01-02"))
}

var (
	japaneseSlashDatePattern = regexp.MustCompile(`(\d{4})/(\d{1,2})/(\d{1,2})`)
	japaneseKanjiDatePattern = regexp.MustCompile(`(\d{4})年(\d{1,2})月(\d{1,2})日`)
)

// parseJapaneseReleaseDate reads a date from either product-page layout:
// "2023/10/27(Fri) 発売" or "2026年8月7日(金)" (fullwidth parentheses too).
func parseJapaneseReleaseDate(raw string) time.Time {
	if m := japaneseSlashDatePattern.FindStringSubmatch(raw); m != nil {
		return dateFromYMD(m[1], m[2], m[3])
	}
	if m := japaneseKanjiDatePattern.FindStringSubmatch(raw); m != nil {
		return dateFromYMD(m[1], m[2], m[3])
	}
	return time.Time{}
}

// japaneseDocumentReleaseDate is the release date printed on a Japanese
// product page. Older pages put it in ".release"; the redesigned pages put
// it in the 発売日 spec.
func japaneseDocumentReleaseDate(doc *goquery.Document) time.Time {
	if doc == nil {
		return time.Time{}
	}
	raw := strings.TrimSpace(doc.Find(".release strong").First().Text())
	if raw == "" {
		raw = normalizeSpace(doc.Find(".products__specLists dt").FilterFunction(func(i int, s *goquery.Selection) bool {
			return normalizeSpace(s.Text()) == "発売日"
		}).First().NextFiltered("dd").Text())
	}
	if raw == "" {
		raw = doc.Find(".release").First().Text()
	}
	return parseJapaneseReleaseDate(raw)
}

// parseEnglishPromoReleaseDate reads one cell of the English promo listing.
// The listing writes day/month/year ("30 / 05 / 2025", "05 / 01 / 2026",
// sometimes a two-digit year). That order does not follow the browser's
// locale. A hidden unix timestamp, when it isn't zero, is the same day and
// is used instead. A zero timestamp with a date that cannot be day-first
// ("8 / 19 / 2021") is read month-first. "Released" and a blank cell have no date.
func parseEnglishPromoReleaseDate(cell *goquery.Selection) time.Time {
	if cell == nil || cell.Length() == 0 {
		return time.Time{}
	}
	if stamp := strings.TrimSpace(cell.Find("span").First().Text()); stamp != "" {
		if n, err := strconv.ParseInt(stamp, 10, 64); err == nil && n > 0 {
			return time.Unix(n, 0).UTC()
		}
	}
	visible := cell.Clone()
	visible.Find("span").Remove()
	return parseEnglishPromoDateText(visible.Text())
}

func parseEnglishPromoDateText(raw string) time.Time {
	raw = strings.NewReplacer("⁄", "/", "∕", "/", "／", "/").Replace(raw)
	var parts []string
	for _, field := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == '/' || unicode.IsSpace(r)
	}) {
		if field != "" {
			parts = append(parts, field)
		}
	}
	if len(parts) != 3 {
		return time.Time{}
	}
	// Day/month/year. The hidden timestamp agrees with that on every dated
	// row that has one. A few undated cells are month/day/year instead, and
	// those are the ones day-first cannot be.
	if date := dateFromYMD(parts[2], parts[1], parts[0]); !date.IsZero() {
		return date
	}
	return dateFromYMD(parts[2], parts[0], parts[1])
}

func dateFromYMD(year, month, day string) time.Time {
	y, errY := strconv.Atoi(year)
	m, errM := strconv.Atoi(month)
	d, errD := strconv.Atoi(day)
	if errY != nil || errM != nil || errD != nil {
		return time.Time{}
	}
	// The promo listing's two-digit years are 20xx ("01 / 01 / 27").
	if y < 100 {
		y += 2000
	}
	if m < 1 || m > 12 || d < 1 || d > 31 {
		return time.Time{}
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != m || t.Day() != d {
		return time.Time{}
	}
	return t
}
