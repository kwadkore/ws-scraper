package fetch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/text/language"
)

const (
	japaneseCardAPIBase          = "https://ws-tcg.com/manage/CardListUser"
	japaneseCardSearchAPI        = japaneseCardAPIBase + "/searchJson"
	japaneseCardFilterOptionsAPI = japaneseCardAPIBase + "/filter-options"
	japanesePRSearchAPI          = "https://ws-tcg.com/manage/pr-card/searchJson"
	japaneseProductsAPI          = "https://ws-tcg.com/wp-json/wp/v2/products"
	japaneseCardImageBase        = "https://ws-tcg.com/wordpress/wp-content/images/cardlist/"
)

var iconTokenRE = regexp.MustCompile(`\[\[([^.\]]+)(?:\.[^\]]+)?\]\]`)

type japaneseFilterOptions struct {
	Sides      []japaneseTitleInfo `json:"sides"`
	Categories []japaneseCategory  `json:"categories"`
	Expansions []japaneseExpansion `json:"expansions"`
}

// japaneseCategory is one product category of the card list's expansion
// filter ("ブースターパック", "エクストラブースター", "PRカード", ...).
type japaneseCategory struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// japaneseTitleInfo is one title family from CardListUser/filter-options.
// The live Japanese deck-rules page loads its title/作品番号 list from this
// same sides array (see theme jquery.rules.js MASTER_API), rather than
// embedding Weiss/Schwarz HTML tables.
type japaneseTitleInfo struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	NameKana    string `json:"name_kana"`
	TitleNumber string `json:"title_number"`
	// Side uses the official cardlist encoding: -1 Weiss, -2 Schwarz, -3 both.
	Side   int `json:"side"`
	DelFlg int `json:"del_flg"`
}

type japaneseExpansion struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Side       string `json:"side"`
	Category   string `json:"category"`
	TitleName  string `json:"title_name"`
	NewestFlg  int    `json:"newest_flg"`
	DispFlg    int    `json:"disp_flg"`
	CreateDate string `json:"create_date"`
	// CategoryName is the name of the category Category identifies, resolved
	// from the filter options' categories; empty when it isn't listed.
	CategoryName string `json:"-"`
}

type japaneseProductPost struct {
	Slug  string `json:"slug"`
	Link  string `json:"link"`
	Title struct {
		Rendered string `json:"rendered"`
	} `json:"title"`
	ProductCats []int `json:"products_cat"`
}

type japaneseCardSearchResponse struct {
	Items     []japaneseCardItem `json:"items"`
	Total     int                `json:"total"`
	Page      int                `json:"page"`
	Limit     int                `json:"limit"`
	PageCount int                `json:"page_count"`
}

type japaneseCardDetailResponse struct {
	Card japaneseCardItem `json:"card"`
}

type japaneseCardItem struct {
	ID           int                   `json:"id"`
	CardNumber   string                `json:"card_number"`
	TitleNumber  string                `json:"title_number"`
	CardName     string                `json:"card_name"`
	CardKind     string                `json:"card_kind"`
	Color        string                `json:"color"`
	Level        string                `json:"level"`
	Cost         string                `json:"cost"`
	Power        string                `json:"power"`
	Soul         string                `json:"soul"`
	CardTrigger  string                `json:"card_trigger"`
	Text         string                `json:"text"`
	Flavor       string                `json:"flavor"`
	Picture      string                `json:"picture"`
	Expansion    int                   `json:"expansion"`
	Rare         string                `json:"rare"`
	Feature1     string                `json:"feature1"`
	Feature2     string                `json:"feature2"`
	Feature3     string                `json:"feature3"`
	Side         string                `json:"side"`
	ExpansionRel *japaneseExpansionRel `json:"expansion_rel"`
}

type japaneseExpansionRel struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	CategoryName string `json:"category_name"`
}

type japanesePRSearchResponse struct {
	Items []japanesePRItem `json:"items"`
	Total int              `json:"total"`
	Page  int              `json:"page"`
	Limit int              `json:"limit"`
}

type japanesePRItem struct {
	CardNumber  string `json:"card_number"`
	DistWay     string `json:"dist_way"`
	DisplayDate string `json:"display_date"`
}

func (c *Client) cardsStreamJapanese(ctx context.Context, cfg Config, urlValues url.Values, cardCh chan<- Card) error {
	filterOptions, err := c.japaneseFilterOptions(ctx)
	if err != nil {
		return fmt.Errorf("fetch japanese filter options: %w", err)
	}
	expansions := filterOptions.expansionMap()

	var tasks []url.Values
	if cfg.GetRecent {
		recent := recentJapaneseExpansionValues(filterOptions)
		if len(recent) == 0 {
			return fmt.Errorf("no recent releases found in %s", japaneseCardFilterOptionsAPI)
		}
		for _, v := range recent {
			taskValues := cloneURLValues(urlValues)
			taskValues.Set("expansion", v.Get("expansion"))
			tasks = append(tasks, taskValues)
		}
	} else {
		tasks = append(tasks, cloneURLValues(urlValues))
	}

	// Once the first search page has been fetched the scrape has started, and
	// any later failure leaves the caller with a partial result. Those are
	// collected and reported together as ErrIncomplete, like the EN scrape.
	var errs []error
	var products japaneseProductCatalog
	productsLoaded := false
	for taskIdx, taskValues := range tasks {
		firstPage, err := c.fetchJapaneseCardSearch(ctx, taskValues, 1)
		if err != nil {
			if taskIdx == 0 {
				return err
			}
			errs = append(errs, fmt.Errorf("fetch search page 1 for %v: %w", taskValues, err))
			continue
		}
		lastPage := firstPage.lastPage()
		found := 0
		for i := 1; i <= lastPage; i++ {
			if i < cfg.PageStart {
				continue
			}

			pageNum := i
			if cfg.Reverse {
				pageNum = lastPage - i + 1
			}

			page := firstPage
			if pageNum != 1 {
				page, err = c.fetchJapaneseCardSearch(ctx, taskValues, pageNum)
				if err != nil {
					err = fmt.Errorf("fetch search page %d for %v: %w", pageNum, taskValues, err)
					c.log().Error("Page-level scrape failure", "error", err)
					errs = append(errs, err)
					continue
				}
			}

			found += len(page.Items)
			for _, item := range page.Items {
				productExpansionID := item.Expansion
				if rel := item.ExpansionRel; rel != nil && rel.ID != 0 {
					productExpansionID = rel.ID
				}

				expansion := expansions[item.Expansion]
				card := cardFromJapaneseAPIItem(siteConfigs[Japanese], item, expansion, c.log())
				if isJapanesePromoCard(card) {
					applyExpansionMetadata(&card, c.resolvePromoExpansionMetadata(ctx, Japanese, card))
				} else {
					meta := unmatchedProductExpansionMetadata(card)
					if category, ok := japaneseProductCategoryID(expansions[productExpansionID].Category); ok {
						if !productsLoaded {
							productsLoaded = true
							var catalogErr error
							products, catalogErr = c.japaneseProductCatalog(ctx)
							if catalogErr != nil {
								c.log().Warn("Could not load Japanese product catalog", "error", catalogErr)
							}
						}
						meta = c.resolveJapaneseProductExpansionMetadata(ctx, card, category, products)
					}
					applyExpansionMetadata(&card, meta)
				}
				if cfg.GetImages {
					if img, err := getImageWithClient(ctx, c, card.ImageURL); err != nil {
						c.log().Error(fmt.Sprintf("Problem getting image for %s: %v", card.CardNumber, err))
					} else {
						card.Image = img
					}
				}
				cardCh <- card
			}
		}
		// A partial scrape (PageStart) can't be expected to match the site's count.
		if cfg.PageStart <= 1 && found != firstPage.Total {
			err := resultCountMismatch(firstPage.Total, found, taskValues)
			c.log().Error("Page-level scrape failure", "error", err)
			errs = append(errs, err)
		}
	}

	return incompleteError(errs)
}

func (c *Client) fetchJapaneseCardSearch(ctx context.Context, params url.Values, page int) (japaneseCardSearchResponse, error) {
	var out japaneseCardSearchResponse
	resp, err := c.request(ctx, requestOptions{
		Method:  http.MethodGet,
		URL:     withQuery(japaneseCardSearchAPI, params, page),
		Referer: siteConfigs[Japanese].cardListURL,
	})
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return out, fmt.Errorf("parse japanese card search json: %w", err)
	}
	return out, nil
}

func (r japaneseCardSearchResponse) lastPage() int {
	if r.PageCount > 0 {
		return r.PageCount
	}
	if r.Limit > 0 && r.Total > 0 {
		return int(math.Ceil(float64(r.Total) / float64(r.Limit)))
	}
	return 1
}

func (c *Client) japaneseFilterOptions(ctx context.Context) (japaneseFilterOptions, error) {
	c.jpFilterMu.Lock()
	if c.jpFilterOptions != nil {
		options := *c.jpFilterOptions
		c.jpFilterMu.Unlock()
		return options, nil
	}
	c.jpFilterMu.Unlock()

	resp, err := c.request(ctx, requestOptions{
		Method:  http.MethodGet,
		URL:     japaneseCardFilterOptionsAPI,
		Referer: siteConfigs[Japanese].cardListURL,
	})
	if err != nil {
		return japaneseFilterOptions{}, err
	}

	var options japaneseFilterOptions
	if err := json.Unmarshal(resp.Body, &options); err != nil {
		return japaneseFilterOptions{}, fmt.Errorf("parse japanese filter options json: %w", err)
	}
	options.normalize()

	c.jpFilterMu.Lock()
	defer c.jpFilterMu.Unlock()
	if c.jpFilterOptions == nil {
		c.jpFilterOptions = &options
	}
	return *c.jpFilterOptions, nil
}

// normalize cleans the expansion and category names the site stores as HTML
// and resolves each expansion's category name.
func (o *japaneseFilterOptions) normalize() {
	categoryNames := make(map[string]string, len(o.Categories))
	for _, category := range o.Categories {
		categoryNames[strconv.Itoa(category.ID)] = cleanSiteName(category.Name)
	}
	for i := range o.Expansions {
		o.Expansions[i].Name = cleanSiteName(o.Expansions[i].Name)
		o.Expansions[i].CategoryName = categoryNames[strings.TrimSpace(o.Expansions[i].Category)]
	}
}

func (o japaneseFilterOptions) expansionMap() map[int]japaneseExpansion {
	out := make(map[int]japaneseExpansion, len(o.Expansions))
	for _, exp := range o.Expansions {
		out[exp.ID] = exp
	}
	return out
}

func recentJapaneseExpansionValues(options japaneseFilterOptions) []url.Values {
	expansions := append([]japaneseExpansion(nil), options.Expansions...)
	sort.SliceStable(expansions, func(i, j int) bool {
		return expansions[i].CreateDate > expansions[j].CreateDate
	})

	var out []url.Values
	for _, exp := range expansions {
		if exp.DispFlg != 1 || exp.NewestFlg != 1 {
			continue
		}
		out = append(out, url.Values{
			"show_page_count": {"100"},
			"parallel":        {"0"},
			"expansion":       {strconv.Itoa(exp.ID)},
		})
	}
	return out
}

// cardFromJapaneseAPIItem builds a card from a search result. expansion is the
// filter list's entry for the expansion the card was found under; the card's
// own expansion_rel, when the site sends one, takes precedence.
func cardFromJapaneseAPIItem(config siteConfig, item japaneseCardItem, expansion japaneseExpansion, logger *slog.Logger) Card {
	cardNumber := sanitizeCardNumber(item.CardNumber)
	setID, release, releasePackID, cardID := parseCardNumber(cardNumber, logger)
	expansionName, expansionCategory := expansion.Name, expansion.CategoryName
	if rel := item.ExpansionRel; rel != nil {
		if name := cleanSiteName(rel.Name); name != "" {
			expansionName = name
		}
		// The filter entry's category only describes the card's expansion when
		// the two are the same expansion.
		if category := cleanSiteName(rel.CategoryName); category != "" || rel.ID != expansion.ID {
			expansionCategory = category
		}
	}

	// Card names can hold entities (&#9829;, &hearts;) and struck-out markup
	// (<s>…</s>). Only the entities are decoded: the struck-out part is printed
	// on the card, so the markup stays for consumers to render.
	name := normalizeSpace(html.UnescapeString(item.CardName))

	cardType, typeFailure := cardTypeFromJapaneseAPI(item.CardKind)
	var parseFailures []string
	if typeFailure != "" {
		loggerOrDefault(logger).With("cardnumber", cardNumber).Warn("Non-fatal card type parse failure", "failure", typeFailure)
		parseFailures = []string{typeFailure}
	}
	ability, abilityFailures := splitJapaneseAPIText(item.Text)
	for _, failure := range abilityFailures {
		loggerOrDefault(logger).With("cardnumber", cardNumber).Warn("Non-fatal text parse failure", "failure", failure)
	}
	parseFailures = append(parseFailures, abilityFailures...)
	triggers, triggerFailures := triggersFromIconString(item.CardTrigger)
	for _, failure := range triggerFailures {
		loggerOrDefault(logger).With("cardnumber", cardNumber).Warn("Non-fatal trigger parse failure", "failure", failure)
	}
	parseFailures = append(parseFailures, triggerFailures...)

	card := Card{
		CardNumber:        cardNumber,
		SetID:             setID,
		ExpansionName:     expansionName,
		ExpansionCategory: expansionCategory,
		Sides:             sidesFromJapaneseAPI(item.Side),
		Release:           release,
		ReleasePackID:     releasePackID,
		ID:                cardID,
		Language:          language.Japanese.String(),
		Type:              cardType,
		ParseFailures:     parseFailures,
		Name:              name,
		Level:             parseNumericStat(item.Level),
		Cost:              parseNumericStat(item.Cost),
		FlavorText:        cleanOptionalText(item.Flavor),
		Color:             colorFromIconString(item.Color),
		Power:             parseNumericStat(item.Power),
		Rarity:            normalizeSpace(item.Rare),
		Text:              ability,
		Triggers:          triggers,
		Traits:            traitsFromJapaneseAPI(item.Feature1, item.Feature2, item.Feature3),
		// Soul comes from the soul field, not from card kind. The site sometimes
		// reports cards under an unknown card_kind (NIK/S135-P02S is "1",
		// while characters are "2") while still listing soul icons.
		Soul: soulFromIconString(item.Soul),
	}
	defaultCharacterSoul(&card)
	if fullURL, err := joinPath(config.baseURL, japaneseCardImageBase+item.Picture); err == nil {
		card.ImageURL = fullURL.String()
	} else {
		card.ImageURL = japaneseCardImageBase + item.Picture
	}
	return card
}

type japaneseProductKey struct {
	category int
	title    string
}

// japaneseProductVariant tells apart products that share a category and title:
// a trial deck and its trial deck+, or a booster and its comeback booster.
type japaneseProductVariant int

const (
	japaneseProductStandard japaneseProductVariant = iota
	japaneseProductPlus
	japaneseProductComeback
)

type japaneseCatalogProduct struct {
	post    japaneseProductPost
	variant japaneseProductVariant
}

type japaneseProductCatalog map[japaneseProductKey][]japaneseCatalogProduct

func (c *Client) resolveJapaneseProductExpansionMetadata(ctx context.Context, card Card, category int, catalog japaneseProductCatalog) resolvedExpansion {
	// The card list and WordPress catalog have separate IDs. A full title and
	// category identify a product only when the catalog has a single match.
	// Some expansions aren't one product, such as the yearly trial deck
	// roundups (2010年度トライアルデッキ【S】).
	title, variant := japaneseProductTitleKey(card.ExpansionName)
	matches := catalog[japaneseProductKey{category, title}]
	if len(matches) > 1 {
		var sameVariant []japaneseCatalogProduct
		for _, match := range matches {
			if match.variant == variant {
				sameVariant = append(sameVariant, match)
			}
		}
		matches = sameVariant
	}
	if len(matches) != 1 {
		return unmatchedProductExpansionMetadata(card)
	}

	product := matches[0].post
	card.ExpansionSlug = product.Slug
	card.ExpansionProductURL = product.Link
	card.ExpansionProductDisplayName = cleanProductPageTitle(cleanSiteName(product.Title.Rendered))
	return c.resolveProductExpansionMetadata(ctx, card)
}

func (c *Client) japaneseProductCatalog(ctx context.Context) (japaneseProductCatalog, error) {
	c.jpProductsMu.Lock()
	defer c.jpProductsMu.Unlock()
	if c.jpProducts != nil {
		return c.jpProducts, nil
	}

	// The title search can rank a recent sequel above the original release.
	// Index the paginated official catalog once per client so matching does
	// not depend on relevance, search tokenization, or publication order.
	catalog := make(japaneseProductCatalog)
	const pageSize = 100
	for page, pages := 1, 1; page <= pages; page++ {
		values := url.Values{
			"_fields":  {"link,title,slug,products_cat"},
			"orderby":  {"id"},
			"order":    {"asc"},
			"per_page": {strconv.Itoa(pageSize)},
			"page":     {strconv.Itoa(page)},
		}
		resp, err := c.request(ctx, requestOptions{
			Method:  http.MethodGet,
			URL:     japaneseProductsAPI + "?" + values.Encode(),
			Referer: siteConfigs[Japanese].cardListURL,
		})
		if err != nil {
			return nil, err
		}

		var products []japaneseProductPost
		if err := json.Unmarshal(resp.Body, &products); err != nil {
			return nil, fmt.Errorf("parse Japanese product catalog page %d: %w", page, err)
		}
		if page == 1 {
			if total, err := strconv.Atoi(resp.Header.Get("X-WP-TotalPages")); err == nil && total > 0 {
				pages = total
			} else if len(products) == pageSize {
				return nil, fmt.Errorf("Japanese product catalog is missing its page count")
			}
		}
		for _, product := range products {
			catalog.add(product)
		}
	}
	c.jpProducts = catalog
	return catalog, nil
}

// add indexes a product under each of its categories by its title's key.
func (catalog japaneseProductCatalog) add(product japaneseProductPost) {
	title, variant := japaneseProductTitleKey(cleanProductPageTitle(cleanSiteName(product.Title.Rendered)))
	if title == "" || product.Link == "" || product.Slug == "" {
		return
	}
	for _, category := range product.ProductCats {
		key := japaneseProductKey{category, title}
		catalog[key] = append(catalog[key], japaneseCatalogProduct{product, variant})
	}
}

var japaneseProductTitleQuotes = strings.NewReplacer("「", "", "」", "", "『", "", "』", "", "’", "'", "‘", "'", "”", "\"", "“", "\"")

// japaneseCardListTagPattern matches the product type tag card list expansion
// names start with ("[TD+]", "[CB]", "[ID]").
var japaneseCardListTagPattern = regexp.MustCompile(`^\[([^\]]*)\]`)

// japaneseCardListTagVariants are the tags that name a variant. Any other tag
// is dropped without one.
var japaneseCardListTagVariants = map[string]japaneseProductVariant{
	"cb":  japaneseProductComeback,
	"td+": japaneseProductPlus,
	"tdp": japaneseProductPlus,
}

// japaneseProductTypePrefixes are the product types WordPress titles start
// with, longest first where one starts another. Older extras are labeled
// エクストラパック.
var japaneseProductTypePrefixes = []struct {
	prefix  string
	variant japaneseProductVariant
}{
	{"トライアルデッキ+(プラス)", japaneseProductPlus},
	{"トライアルデッキ plus", japaneseProductPlus},
	{"トライアルデッキ+", japaneseProductPlus},
	{"トライアルデッキ", japaneseProductStandard},
	{"エクストラブースター", japaneseProductStandard},
	{"エクストラパック", japaneseProductStandard},
	{"プレミアムブースター", japaneseProductStandard},
	{"ブースターパック", japaneseProductStandard},
	{"イントロデッキ", japaneseProductStandard},
	{"ジョークブースター", japaneseProductStandard},
	{"カムバックブースター", japaneseProductComeback},
}

// japaneseProductTitleKey returns the key a card list expansion name or a
// WordPress product title is matched by: the title without its product type,
// tag, or separator, with quotes and spaces removed. The variant is the one
// the type or tag names.
func japaneseProductTitleKey(raw string) (string, japaneseProductVariant) {
	title := strings.TrimPrefix(productTitleText(raw), "ヴァイスシュヴァルツ ")
	variant := japaneseProductStandard
	if m := japaneseCardListTagPattern.FindStringSubmatch(title); m != nil {
		title = title[len(m[0]):]
		variant = japaneseCardListTagVariants[m[1]]
	} else {
		for _, p := range japaneseProductTypePrefixes {
			if remainder, found := strings.CutPrefix(title, p.prefix); found {
				title, variant = remainder, p.variant
				break
			}
		}
	}
	// Newer titles separate the type from the title: "ブースターパック / Disney100".
	title = strings.TrimPrefix(strings.TrimSpace(title), "/")
	return strings.Join(strings.Fields(japaneseProductTitleQuotes.Replace(title)), ""), variant
}

func japaneseProductCategoryID(category string) (int, bool) {
	switch strings.TrimSpace(category) {
	case "1":
		return 15, true // booster-pack
	case "2":
		return 17, true // extra-booster
	case "3":
		return 14, true // trial-deck
	case "4":
		return 18, true // others
	case "6":
		return 16, true // premium-booster
	default:
		return 0, false
	}
}

func isJapanesePromoCard(card Card) bool {
	if strings.EqualFold(card.Rarity, "PR") {
		return true
	}
	return strings.Contains(strings.ToUpper(card.ID), "P")
}

func sidesFromJapaneseAPI(raw string) []Side {
	switch strings.TrimSpace(raw) {
	case "-1":
		return []Side{SideWeiss}
	case "-2":
		return []Side{SideSchwarz}
	case "-3":
		return []Side{SideWeiss, SideSchwarz}
	default:
		return nil
	}
}

// cardTypeFromJapaneseAPI maps the search API's card_kind. Characters are "2",
// events "3", and climaxes "4". Any other non-empty kind is a parse failure
// (NIK/S135-P02S is "1") so the type stays empty and the failure is recorded.
func cardTypeFromJapaneseAPI(raw string) (CardType, string) {
	switch strings.TrimSpace(raw) {
	case "2":
		return CardTypeCharacter, ""
	case "3":
		return CardTypeEvent, ""
	case "4":
		return CardTypeClimax, ""
	default:
		return "", unknownCardTypeFailure(raw)
	}
}

func colorFromIconString(raw string) CardColor {
	switch firstIconName(raw) {
	case "blue":
		return CardColorBlue
	case "green":
		return CardColorGreen
	case "red":
		return CardColorRed
	case "yellow":
		return CardColorYellow
	case "purple":
		return CardColorPurple
	default:
		if color, ok := jpTextColorMap[normalizeSpace(raw)]; ok {
			return color
		}
		return CardColor(strings.ToUpper(normalizeSpace(raw)))
	}
}

func soulFromIconString(raw string) *int {
	count := 0
	for _, name := range iconNames(raw) {
		if name == "soul" {
			count++
		}
	}
	if count == 0 {
		return parseNumericStat(raw)
	}
	return &count
}

func triggersFromIconString(raw string) (triggers []Trigger, failures []string) {
	for _, name := range iconNames(raw) {
		trigger, ok := triggersMap[name]
		if !ok {
			failures = append(failures, fmt.Sprintf("unknown trigger icon: %s", name))
			continue
		}
		triggers = append(triggers, trigger)
	}
	return triggers, failures
}

func iconNames(raw string) []string {
	var names []string
	for _, match := range iconTokenRE.FindAllStringSubmatch(raw, -1) {
		names = append(names, strings.ToLower(strings.TrimSpace(match[1])))
	}
	return names
}

func firstIconName(raw string) string {
	names := iconNames(raw)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

func traitsFromJapaneseAPI(features ...string) []string {
	var traits []string
	for _, feature := range features {
		feature = cleanOptionalText(feature)
		if feature == "" {
			continue
		}
		parts := strings.Split(feature, "・")
		for _, part := range parts {
			part = cleanOptionalText(part)
			if part != "" {
				traits = append(traits, part)
			}
		}
	}
	return traits
}

// splitJapaneseAPIText splits rules text into lines, replacing icon tags with
// text tokens (see replaceTextIconTags).
func splitJapaneseAPIText(raw string) (out []string, failures []string) {
	raw = strings.ReplaceAll(raw, "<br />", "\n")
	raw = strings.ReplaceAll(raw, "<br/>", "\n")
	raw = strings.ReplaceAll(raw, "<br>", "\n")
	raw = html.UnescapeString(raw)
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader([]byte(raw)))
	if err == nil {
		raw = doc.Text()
	}

	raw, failures = replaceTextIconTags(raw)

	for _, part := range strings.Split(raw, "\n") {
		part = cleanOptionalText(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out, failures
}

func cleanOptionalText(raw string) string {
	raw = normalizeSpace(html.UnescapeString(raw))
	if raw == "" || regexp.MustCompile(`^[-－ー—―]+$`).MatchString(raw) {
		return ""
	}
	return raw
}

func cloneURLValues(values url.Values) url.Values {
	out := make(url.Values, len(values))
	for k, v := range values {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func withQuery(rawURL string, params url.Values, page int) string {
	values := cloneURLValues(params)
	if page > 0 {
		values.Set("page", strconv.Itoa(page))
	}
	if values.Get("show_page_count") != "" && values.Get("limit") == "" {
		values.Set("limit", values.Get("show_page_count"))
	}
	if len(values) == 0 {
		return rawURL
	}
	return rawURL + "?" + values.Encode()
}

func (c *Client) fetchJapanesePromoListingEntries(ctx context.Context) (map[string]promoListingEntry, error) {
	entries := make(map[string]promoListingEntry)
	for page := 1; ; page++ {
		params := url.Values{"limit": {"100"}}
		resp, err := c.request(ctx, requestOptions{
			Method:  http.MethodGet,
			URL:     withQuery(japanesePRSearchAPI, params, page),
			Referer: japanesePromoListingURL,
		})
		if err != nil {
			return nil, err
		}

		var parsed japanesePRSearchResponse
		if err := json.Unmarshal(resp.Body, &parsed); err != nil {
			return nil, fmt.Errorf("parse japanese pr listing json: %w", err)
		}
		for _, item := range parsed.Items {
			cardNumber := normalizePromoCardNumber(item.CardNumber)
			if cardNumber == "" {
				continue
			}
			entries[cardNumber] = promoListingEntry{
				CardNumber:  cardNumber,
				DisplayName: cleanSiteName(item.DistWay),
				ReleaseDate: parseJapaneseReleaseDate(item.DisplayDate),
			}
		}

		if parsed.Limit <= 0 || page*parsed.Limit >= parsed.Total || len(parsed.Items) == 0 {
			break
		}
	}
	return entries, nil
}
