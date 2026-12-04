package productpreview

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

var decimal = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,4})?$`)
var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

func extract(body []byte, page *url.URL) (Preview, string) {
	tokens := html.NewTokenizer(bytes.NewReader(body))
	meta := make(map[string]string)
	conflicting := make(map[string]bool)
	var products, groups []map[string]any
	for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		token := tokens.Token()
		switch token.Data {
		case "meta":
			key := strings.ToLower(strings.TrimSpace(attr(token, "property")))
			if key == "" {
				key = strings.ToLower(strings.TrimSpace(attr(token, "name")))
			}
			switch key {
			case "og:title", "og:image", "twitter:title", "twitter:image",
				"product:price:amount", "product:price:currency", "og:price:amount", "og:price:currency":
				value := strings.TrimSpace(attr(token, "content"))
				if value == "" || conflicting[key] {
					continue
				}
				if previous, seen := meta[key]; seen && previous != value {
					delete(meta, key)
					conflicting[key] = true
					continue
				}
				meta[key] = value
			}
		case "script":
			if kind == html.StartTagToken && strings.EqualFold(strings.TrimSpace(attr(token, "type")), "application/ld+json") && tokens.Next() == html.TextToken {
				decoder := json.NewDecoder(bytes.NewReader(tokens.Raw()))
				decoder.UseNumber()
				var data any
				if json.Valid(tokens.Raw()) && decoder.Decode(&data) == nil {
					for _, candidate := range nodes(data) {
						if typed(candidate, "ProductGroup") {
							groups = append(groups, candidate)
						} else if typed(candidate, "Product") {
							products = append(products, candidate)
						}
					}
				}
			}
		}
	}
	var preview Preview
	var imageRef string
	var primary, group map[string]any
	if len(groups) == 1 {
		group = groups[0]
		primary = matchingVariant(group["hasVariant"], page)
	} else if len(groups) == 0 && len(products) == 1 {
		primary = products[0]
	}
	for _, product := range []map[string]any{primary, group} {
		if preview.Name == "" {
			preview.Name = nameText(stringValue(product["name"]))
		}
		asset := product["image"]
		if list, ok := asset.([]any); ok && len(list) > 0 {
			asset = list[0]
		}
		if object, ok := asset.(map[string]any); ok {
			asset = object["url"]
		}
		if imageRef == "" {
			imageRef = imageLink(stringValue(asset))
		}
	}
	offers := primary["offers"]
	if offers == nil {
		offers = group["offers"]
	}
	preview.Price, preview.Currency = offerPrice(offers)
	if preview.Name == "" {
		preview.Name = nameText(meta["og:title"])
		if preview.Name == "" {
			preview.Name = nameText(meta["twitter:title"])
		}
	}
	if imageRef == "" {
		imageRef = imageLink(meta["og:image"])
		if imageRef == "" {
			imageRef = imageLink(meta["twitter:image"])
		}
	}
	if preview.Price == "" {
		preview.Price, preview.Currency = pricePair(meta["product:price:amount"], meta["product:price:currency"])
		if preview.Price == "" {
			preview.Price, preview.Currency = pricePair(meta["og:price:amount"], meta["og:price:currency"])
		}
	}
	return preview, imageRef
}

func matchingVariant(value any, page *url.URL) map[string]any {
	if page == nil {
		return nil
	}
	variants, ok := value.([]any)
	if !ok {
		variants = []any{value}
	}
	var match map[string]any
	for _, member := range variants {
		candidate, ok := member.(map[string]any)
		if !ok || !typed(candidate, "Product") {
			continue
		}
		reference := stringValue(candidate["url"])
		if reference == "" || len(reference) > maxURL {
			continue
		}
		resolved, err := page.Parse(reference)
		if err != nil || resolved.String() != page.String() {
			continue
		}
		if match != nil {
			return nil
		}
		match = candidate
	}
	return match
}

func offerPrice(value any) (price, currency string) {
	offers, ok := value.([]any)
	if !ok {
		offers = []any{value}
	}
	var lowest int64
	for _, candidate := range offers {
		offer, ok := candidate.(map[string]any)
		if !ok {
			continue
		}
		field := "price"
		switch {
		case typed(offer, "AggregateOffer"):
			field = "lowPrice"
		case offer["@type"] == nil || typed(offer, "Offer"):
		default:
			continue
		}
		amount, code := pricePair(stringValue(offer[field]), stringValue(offer["priceCurrency"]))
		if amount == "" {
			continue
		}
		if currency != "" && currency != code {
			return "", ""
		}
		whole, fraction, _ := strings.Cut(amount, ".")
		scaled, _ := strconv.ParseInt(whole+(fraction + "0000")[:4], 10, 64)
		if price == "" || scaled < lowest {
			price, currency, lowest = amount, code, scaled
		}
	}
	return price, currency
}

func nodes(value any) []map[string]any {
	var values []any
	switch value := value.(type) {
	case []any:
		values = value
	case map[string]any:
		values = []any{value}
	}
	var result []map[string]any
	for _, value := range values {
		if object, ok := value.(map[string]any); ok {
			result = append(result, object)
			if graph, ok := object["@graph"].([]any); ok {
				for _, node := range graph {
					if child, ok := node.(map[string]any); ok {
						result = append(result, child)
					}
				}
			}
		}
	}
	return result
}

func attr(token html.Token, key string) string {
	for _, attribute := range token.Attr {
		if attribute.Key == key {
			return attribute.Val
		}
	}
	return ""
}

func typed(object map[string]any, kind string) bool {
	matches := func(value any) bool {
		text, ok := value.(string)
		return ok && (text == kind || text == "https://schema.org/"+kind || text == "http://schema.org/"+kind)
	}
	if tags, ok := object["@type"].([]any); ok {
		for _, tag := range tags {
			if matches(tag) {
				return true
			}
		}
		return false
	}
	return matches(object["@type"])
}

func stringValue(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case json.Number:
		return value.String()
	default:
		return ""
	}
}

func nameText(value string) string {
	if !utf8.ValidString(value) || len(value) > 512 || strings.ContainsAny(value, "<>") {
		return ""
	}
	value = strings.Join(strings.Fields(value), " ")
	if strings.ContainsFunc(value, func(char rune) bool { return unicode.IsControl(char) || unicode.Is(unicode.Cf, char) }) {
		return ""
	}
	return value
}

func imageLink(value string) string {
	if len(value) > maxURL {
		return ""
	}
	return strings.TrimSpace(value)
}

func pricePair(price, currency string) (string, string) {
	price, currency = strings.TrimSpace(price), strings.TrimSpace(currency)
	if !decimal.MatchString(price) || !currencyCode.MatchString(currency) {
		return "", ""
	}
	return price, currency
}

func reencode(ctx context.Context, body []byte) []byte {
	var decodeConfig func(io.Reader) (image.Config, error)
	var decode func(io.Reader) (image.Image, error)
	switch http.DetectContentType(body) {
	case "image/jpeg":
		decodeConfig, decode = jpeg.DecodeConfig, jpeg.Decode
	case "image/png":
		decodeConfig, decode = png.DecodeConfig, png.Decode
	default:
		return nil
	}
	config, err := decodeConfig(bytes.NewReader(body))
	if err != nil || config.Width < 1 || config.Height < 1 ||
		config.Width > 4096 || config.Height > 4096 || config.Width*config.Height > 4_000_000 || ctx.Err() != nil {
		return nil
	}
	source, err := decode(cancellableReader{ctx, bytes.NewReader(body)})
	if err != nil || source.Bounds().Dx() != config.Width || source.Bounds().Dy() != config.Height {
		return nil
	}
	width, height := config.Width, config.Height
	if largest := max(width, height); largest > 512 {
		width, height = max(1, width*512/largest), max(1, height*512/largest)
	}
	dest := image.NewRGBA(image.Rect(0, 0, width, height))
	for row := range height {
		if ctx.Err() != nil {
			return nil
		}
		for col := range width {
			dest.Set(col, row, source.At(col*config.Width/width, row*config.Height/height))
		}
	}
	var out bytes.Buffer
	if jpeg.Encode(&out, dest, &jpeg.Options{Quality: 75}) != nil || out.Len() > 128<<10 || ctx.Err() != nil {
		return nil
	}
	return out.Bytes()
}

type cancellableReader struct {
	ctx context.Context
	*bytes.Reader
}

func (reader cancellableReader) Read(buffer []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.Reader.Read(buffer)
}
