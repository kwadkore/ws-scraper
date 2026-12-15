package fetch

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

const (
	englishPromoListingURL   = "https://en.ws-tcg.com/prcards/"
	englishProductArchiveURL = "https://en.ws-tcg.com/products/products-archive/"
	japanesePromoListingURL  = "https://ws-tcg.com/cardlist/card_pr"
)

type resolvedExpansion struct {
	Code        string
	DisplayName string
	ProductURL  string
	SourceType  ExpansionSourceType
	// releaseDate is the linked product's release date.
	releaseDate time.Time
	// cardReleaseDate is this printing's own release date, from a promo
	// listing. It is not the product's date.
	cardReleaseDate time.Time
}

type promoListingEntry struct {
	CardNumber  string
	DisplayName string
	Code        string
	// ReleaseDate is the date the promo listing gives this card.
	ReleaseDate time.Time
}

func applyExpansionMetadata(card *Card, meta resolvedExpansion) {
	card.ExpansionSlug = meta.Code
	card.ExpansionProductDisplayName = meta.DisplayName
	card.ExpansionProductURL = meta.ProductURL
	card.ExpansionSourceType = meta.SourceType
	if date := dateFromTime(meta.releaseDate); date != "" {
		card.ExpansionReleaseDate = date
	}
	if date := dateFromTime(meta.cardReleaseDate); date != "" {
		card.ReleaseDate = date
	}
}

func extractExpansionMetadata(config siteConfig, mainHTML *goquery.Selection) resolvedExpansion {
	if productMeta, ok := extractProductExpansionMetadata(config, mainHTML); ok {
		return productMeta
	}
	return resolvedExpansion{}
}

func extractProductExpansionMetadata(config siteConfig, mainHTML *goquery.Selection) (resolvedExpansion, bool) {
	productLink := findProductLink(config, mainHTML)
	if productLink == nil {
		return resolvedExpansion{}, false
	}

	productURL := productLink.String()
	productSlug := strings.Trim(path.Base(strings.TrimRight(productLink.Path, "/")), "/")

	return resolvedExpansion{
		Code:        productSlug,
		DisplayName: "",
		ProductURL:  productURL,
		SourceType:  ExpansionSourceTypeProductPage,
	}, true
}

func findProductLink(config siteConfig, mainHTML *goquery.Selection) *url.URL {
	var productURL *url.URL
	mainHTML.Find(".p-cards__cardset-link a[href], .p-cards__cardset-wrapper a[href], .cardset a[href]").EachWithBreak(func(i int, sel *goquery.Selection) bool {
		href, ok := sel.Attr("href")
		if !ok {
			return true
		}
		fullURL, err := joinPath(config.baseURL, href)
		if err != nil {
			return true
		}
		if strings.HasPrefix(strings.TrimRight(fullURL.Path, "/")+"/", "/products/") {
			productURL = fullURL
			return false
		}
		return true
	})
	return productURL
}

func (c *Client) resolvePromoExpansionMetadata(ctx context.Context, lang SiteLanguage, card Card) resolvedExpansion {
	meta, _ := c.resolvePromoExpansionMetadataEntry(ctx, lang, card)
	return meta
}

func (c *Client) resolvePromoExpansionMetadataEntry(ctx context.Context, lang SiteLanguage, card Card) (resolvedExpansion, bool) {
	// Use the parsed release/name as fallback metadata when the promo listing
	// is unavailable or doesn't contain this exact card number.
	meta := resolvedExpansion{
		Code:        card.Release,
		DisplayName: card.ExpansionName,
		ProductURL:  "",
		SourceType:  ExpansionSourceTypePromoListing,
	}

	entries, err := c.promoListingEntries(ctx, lang)
	if err != nil {
		return meta, false
	}

	entry, ok := entries[normalizePromoCardNumber(card.CardNumber)]
	if !ok {
		return meta, false
	}

	if entry.DisplayName != "" {
		meta.DisplayName = entry.DisplayName
	}
	if entry.Code != "" {
		meta.Code = entry.Code
	}
	meta.cardReleaseDate = entry.ReleaseDate
	return meta, true
}

func (c *Client) resolveExpansionMetadata(ctx context.Context, lang SiteLanguage, card Card, cardSetReleaseDate time.Time) resolvedExpansion {
	// Promo listings are authoritative for promo printings. Some promo card
	// detail pages link to the underlying product page, even though the card
	// belongs to the PR distribution listed on the official promo page.
	promoMeta, promoMatch := c.resolvePromoExpansionMetadataEntry(ctx, lang, card)
	if promoMatch {
		return promoMeta
	}
	if card.ExpansionProductURL == "" {
		promoMeta.releaseDate = cardSetReleaseDate
		return promoMeta
	}
	meta := c.resolveProductExpansionMetadata(ctx, card)
	if lang == English && !cardSetReleaseDate.IsZero() && !meta.releaseDate.IsZero() &&
		!cardSetReleaseDate.Equal(meta.releaseDate) &&
		englishProductTitleKey(card.ExpansionName) != englishProductTitleKey(meta.DisplayName) {
		if product, ok := c.findEnglishArchiveProduct(ctx, card, cardSetReleaseDate); ok {
			return product
		}
		// The linked product is a different release. The card page still
		// prints this expansion's date next to its name.
		unmatched := unmatchedProductExpansionMetadata(card)
		unmatched.releaseDate = cardSetReleaseDate
		return unmatched
	}
	if meta.releaseDate.IsZero() {
		meta.releaseDate = cardSetReleaseDate
	}
	return meta
}

// unmatchedProductExpansionMetadata is the metadata of a card listed under a
// product's expansion whose product page couldn't be identified. The card
// still comes from a product listing, so only the product's slug and URL are
// unknown, and the expansion name stands in for the product title.
func unmatchedProductExpansionMetadata(card Card) resolvedExpansion {
	return resolvedExpansion{
		DisplayName: card.ExpansionName,
		SourceType:  ExpansionSourceTypeProductPage,
	}
}

func (c *Client) resolveProductExpansionMetadata(ctx context.Context, card Card) resolvedExpansion {
	meta := resolvedExpansion{
		Code:        card.ExpansionSlug,
		DisplayName: card.ExpansionProductDisplayName,
		ProductURL:  card.ExpansionProductURL,
		SourceType:  ExpansionSourceTypeProductPage,
	}
	if card.ExpansionProductURL == "" {
		return meta
	}

	c.productPagesMu.Lock()
	if cached, ok := c.productPages[card.ExpansionProductURL]; ok {
		c.productPagesMu.Unlock()
		if cached.Code == "" {
			cached.Code = meta.Code
		}
		if cached.ProductURL == "" {
			cached.ProductURL = meta.ProductURL
		}
		if cached.SourceType == "" {
			cached.SourceType = meta.SourceType
		}
		return cached
	}
	c.productPagesMu.Unlock()

	fetched, err := c.fetchProductExpansionMetadata(ctx, card.ExpansionProductURL, cardDetailReferer(card))
	if err != nil {
		return meta
	}
	if fetched.Code == "" {
		fetched.Code = meta.Code
	}
	if fetched.DisplayName == "" {
		fetched.DisplayName = meta.DisplayName
	}
	if fetched.ProductURL == "" {
		fetched.ProductURL = meta.ProductURL
	}
	if fetched.SourceType == "" {
		fetched.SourceType = meta.SourceType
	}

	c.productPagesMu.Lock()
	defer c.productPagesMu.Unlock()
	if cached, ok := c.productPages[card.ExpansionProductURL]; ok {
		return cached
	}
	c.productPages[card.ExpansionProductURL] = fetched
	return fetched
}

func (c *Client) fetchProductExpansionMetadata(ctx context.Context, productURL string, referer string) (resolvedExpansion, error) {
	resp, err := c.request(ctx, requestOptions{
		Method:  http.MethodGet,
		URL:     productURL,
		Referer: referer,
	})
	if err != nil {
		return resolvedExpansion{}, err
	}

	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(resp.Body))
	if err != nil {
		return resolvedExpansion{}, err
	}

	meta := resolvedExpansion{
		DisplayName: parseProductDisplayName(productURL, doc),
		ProductURL:  productURL,
		SourceType:  ExpansionSourceTypeProductPage,
	}
	switch {
	case strings.HasPrefix(productURL, siteConfigs[English].baseURL):
		doc.Find(".p-products__item-detail dl").EachWithBreak(func(_ int, item *goquery.Selection) bool {
			if normalizeSpace(item.Find("dt").Text()) != "Release" {
				return true
			}
			meta.releaseDate = parseEnglishReleaseDate(item.Find("dd").Text())
			return false
		})
	case strings.HasPrefix(productURL, siteConfigs[Japanese].baseURL):
		meta.releaseDate = japaneseDocumentReleaseDate(doc)
	}
	return meta, nil
}

func englishCardSetReleaseDate(page *goquery.Selection, expansionName string) time.Time {
	title := englishProductTitleKey(expansionName)
	if title == "" {
		return time.Time{}
	}
	sets := page.Find(".p-cards__cardset-item").FilterFunction(func(_ int, set *goquery.Selection) bool {
		return englishProductTitleKey(set.Find(".ttl").Text()) == title
	})
	if sets.Length() != 1 {
		return time.Time{}
	}
	return parseEnglishReleaseDate(sets.Find(".date").Text())
}

// findEnglishArchiveProduct returns the product the archive lists with the
// card's set title and release date, and whether exactly one matched.
func (c *Client) findEnglishArchiveProduct(ctx context.Context, card Card, release time.Time) (resolvedExpansion, bool) {
	// Card detail pages can link to another set's product. The set heading
	// supplies the name and date independently of the product link.
	products, err := c.englishArchiveProducts(ctx, release.Year())
	if err != nil {
		c.log().Warn("Could not load English product archive", "year", release.Year(), "error", err)
		return resolvedExpansion{}, false
	}
	title := englishProductTitleKey(card.ExpansionName)
	extra := strings.HasPrefix(productTitleText(card.ExpansionName), "[ex]")
	var match resolvedExpansion
	for _, product := range products {
		if title == "" || !release.Equal(product.releaseDate) || title != englishProductTitleKey(product.DisplayName) {
			continue
		}
		// The English card list uses [EX] for both extra and premium boosters.
		// A regular booster or trial deck can share the same title and date.
		productTitle := productTitleText(product.DisplayName)
		if extra && (strings.HasPrefix(productTitle, "trial deck ") ||
			strings.HasPrefix(productTitle, "trial deck+") ||
			strings.HasPrefix(productTitle, "booster pack ")) {
			continue
		}
		if match.ProductURL != "" && match.ProductURL != product.ProductURL {
			return resolvedExpansion{}, false
		}
		match = product
	}
	return match, match.ProductURL != ""
}

// englishArchiveProducts returns the products the English archive lists for a
// release year. A year whose archive page fails to load has no products for
// the rest of the client's life, so a failing page isn't requested again for
// every card that needs it.
func (c *Client) englishArchiveProducts(ctx context.Context, year int) ([]resolvedExpansion, error) {
	c.enProductsMu.Lock()
	defer c.enProductsMu.Unlock()
	if products, ok := c.enProducts[year]; ok {
		return products, nil
	}

	doc, err := c.getDocument(ctx, englishProductArchiveURL+"?release="+strconv.Itoa(year), siteConfigs[English].cardListURL)
	if err != nil {
		c.enProducts[year] = nil
		return nil, err
	}
	var products []resolvedExpansion
	doc.Find(".c-product__list .c-product__item > a[href]").Each(func(_ int, item *goquery.Selection) {
		productURL, err := joinPath(siteConfigs[English].baseURL, item.AttrOr("href", ""))
		if err != nil || productURL.Host != "en.ws-tcg.com" || path.Dir(strings.TrimRight(productURL.Path, "/")) != "/products" {
			return
		}
		products = append(products, resolvedExpansion{
			Code:        path.Base(productURL.Path),
			DisplayName: cleanProductPageTitle(item.Find(".c-product__ttl").Text()),
			ProductURL:  productURL.String(),
			SourceType:  ExpansionSourceTypeProductPage,
			releaseDate: parseEnglishReleaseDate(item.Find(".c-product_release-date").Text()),
		})
	})
	c.enProducts[year] = products
	return products, nil
}

func productTitleText(raw string) string {
	return strings.ToLower(normalizeSpace(norm.NFKC.String(raw)))
}

func englishProductTitleKey(raw string) string {
	title := productTitleText(raw)
	for _, prefix := range []string{
		"[ex]", "extra booster pack ", "extra booster ", "premium booster pack ", "premium booster ",
		"booster pack ", "trial deck+ ", "trial deck ",
	} {
		if name, found := strings.CutPrefix(title, prefix); found {
			return strings.TrimSpace(name)
		}
	}
	return title
}

func parseEnglishReleaseDate(raw string) time.Time {
	// The card set headings abbreviate months and can include a trailing
	// period. The product catalog spells the same months out.
	month, dayYear, found := strings.Cut(normalizeSpace(raw), " ")
	if !found || len(month) < 3 {
		return time.Time{}
	}
	date, _ := time.Parse("Jan 2, 2006", month[:3]+" "+dayYear)
	return date
}

func (c *Client) promoListingEntries(ctx context.Context, lang SiteLanguage) (map[string]promoListingEntry, error) {
	c.promoListingsMu.Lock()
	if entries, ok := c.promoListings[lang]; ok {
		c.promoListingsMu.Unlock()
		return entries, nil
	}
	c.promoListingsMu.Unlock()

	entries, err := c.fetchPromoListingEntries(ctx, lang)
	if err != nil {
		return nil, err
	}

	c.promoListingsMu.Lock()
	defer c.promoListingsMu.Unlock()
	if existing, ok := c.promoListings[lang]; ok {
		return existing, nil
	}
	c.promoListings[lang] = entries
	return entries, nil
}

func (c *Client) fetchPromoListingEntries(ctx context.Context, lang SiteLanguage) (map[string]promoListingEntry, error) {
	var rawURL string
	switch lang {
	case English:
		rawURL = englishPromoListingURL
	case Japanese:
		return c.fetchJapanesePromoListingEntries(ctx)
	default:
		return nil, fmt.Errorf("unsupported language for promo listing: %v", lang)
	}

	resp, err := c.request(ctx, requestOptions{
		Method: http.MethodGet,
		URL:    rawURL,
	})
	if err != nil {
		return nil, err
	}

	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(resp.Body))
	if err != nil {
		return nil, err
	}

	switch lang {
	case English:
		return parseEnglishPromoListing(doc), nil
	case Japanese:
		return parseJapanesePromoListing(doc), nil
	default:
		return nil, fmt.Errorf("unsupported language for promo listing: %v", lang)
	}
}

func parseEnglishPromoListing(doc *goquery.Document) map[string]promoListingEntry {
	return parsePromoListingTables(doc, map[string][]string{
		"card":         {"card no."},
		"display_name": {"distribution"},
		"release_date": {"release date"},
	})
}

func parseJapanesePromoListing(doc *goquery.Document) map[string]promoListingEntry {
	return parsePromoListingTables(doc, map[string][]string{
		"card":         {"カード番号"},
		"display_name": {"主な配布方法", "配布方法"},
	})
}

func parsePromoListingTables(doc *goquery.Document, headerMatchers map[string][]string) map[string]promoListingEntry {
	entries := make(map[string]promoListingEntry)
	doc.Find("table").Each(func(i int, table *goquery.Selection) {
		headers := collectTableHeaders(table)
		cardIdx := findHeaderIndex(headers, headerMatchers["card"]...)
		displayNameIdx := findHeaderIndex(headers, headerMatchers["display_name"]...)
		dateIdx := findHeaderIndex(headers, headerMatchers["release_date"]...)
		if cardIdx == -1 || displayNameIdx == -1 {
			return
		}

		table.Find("tr").Each(func(i int, row *goquery.Selection) {
			cells := row.Find("td")
			if cells.Length() == 0 {
				return
			}
			cardNumber := normalizePromoCardNumber(cells.Eq(cardIdx).Text())
			if cardNumber == "" {
				return
			}
			entry := promoListingEntry{
				CardNumber:  cardNumber,
				DisplayName: normalizeSpace(cells.Eq(displayNameIdx).Text()),
			}
			if dateIdx >= 0 && dateIdx < cells.Length() {
				entry.ReleaseDate = parseEnglishPromoReleaseDate(cells.Eq(dateIdx))
			}
			entries[cardNumber] = entry
		})
	})
	return entries
}

func collectTableHeaders(table *goquery.Selection) []string {
	var headers []string
	table.Find("tr").First().Find("th").Each(func(i int, th *goquery.Selection) {
		headers = append(headers, normalizeSpace(th.Text()))
	})
	return headers
}

func findHeaderIndex(headers []string, candidates ...string) int {
	for i, header := range headers {
		normalized := strings.ToLower(normalizeSpace(header))
		for _, candidate := range candidates {
			if normalized == strings.ToLower(candidate) {
				return i
			}
		}
	}
	return -1
}

func normalizePromoCardNumber(raw string) string {
	raw = normalizeSpace(raw)
	raw = strings.ReplaceAll(raw, " ", "")
	return sanitizeCardNumber(raw)
}

func normalizeSpace(raw string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
}

func parseProductDisplayName(productURL string, doc *goquery.Document) string {
	var raw string
	switch {
	case strings.Contains(productURL, "en.ws-tcg.com"):
		raw = doc.Find(".p-products__item-detail .p-products__ttl").First().Text()
	case strings.Contains(productURL, "ws-tcg.com"):
		raw = doc.Find(".products__articleName").First().Text()
		if strings.TrimSpace(raw) == "" {
			raw = doc.Find(".entry-content h3").First().Text()
		}
	}
	return cleanProductPageTitle(raw)
}

func cleanProductPageTitle(raw string) string {
	raw = normalizeSpace(raw)
	if raw == "" {
		return ""
	}
	for _, sep := range []string{" | ", " ｜ "} {
		if before, _, ok := strings.Cut(raw, sep); ok {
			raw = before
			break
		}
	}
	return strings.TrimSpace(raw)
}

func cardDetailReferer(card Card) string {
	cardNumber := url.QueryEscape(card.CardNumber)
	switch card.Language {
	case language.English.String():
		return fmt.Sprintf("%s?cardno=%s", siteConfigs[English].cardListURL, cardNumber)
	case language.Japanese.String():
		return fmt.Sprintf("%s?cardno=%s", siteConfigs[Japanese].cardListURL, cardNumber)
	}
	return ""
}
