package productpreview

import (
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var amazonProductPath = regexp.MustCompile(`^/(?:(?:[^/]+/)?dp|gp/product)/[A-Z0-9]{10}(?:/ref=[^/]+)?/?$`)
var amazonUSD = regexp.MustCompile(`^\$(?:[0-9]+|[0-9]{1,3}(?:,[0-9]{3})+)\.[0-9]{2}$`)

func amazonProductPage(page *url.URL) bool {
	return amazonHost(page) && page.Hostname() != "a.co" &&
		amazonProductPath.MatchString(page.EscapedPath())
}

func amazonHost(page *url.URL) bool {
	return page != nil && (page.Hostname() == "www.amazon.com" || page.Hostname() == "amazon.com" || page.Hostname() == "a.co")
}

func amazonRobotCheck(doc *html.Node) bool {
	for node := range amazonElements(doc) {
		if amazonAttr(node, "id") == "captchacharacters" || node.Data == "input" && amazonAttr(node, "name") == "captchacharacters" {
			return true
		}
		if node.Data == "form" && amazonAttr(node, "action") == "/errors/validateCaptcha" {
			return true
		}
	}
	return false
}

func fillAmazonProduct(doc *html.Node, preview Preview, imageRef string) (Preview, string) {
	var title, image *html.Node
	var price string
	var conflictingPrice, duplicateTitle, duplicateImage bool
	for node := range amazonElements(doc) {
		switch amazonAttr(node, "id") {
		case "productTitle":
			duplicateTitle = duplicateTitle || title != nil
			title = node
		case "landingImage":
			if node.Data == "img" {
				duplicateImage = duplicateImage || image != nil
				image = node
			}
		}
		if preview.Price != "" || !amazonClass(node, "a-offscreen") {
			continue
		}
		text := amazonText(node)
		if !amazonUSD.MatchString(text) || !amazonMainPrice(node) {
			continue
		}
		amount, _ := pricePair(strings.ReplaceAll(text[1:], ",", ""), "USD")
		if amount != "" {
			conflictingPrice = conflictingPrice || price != "" && price != amount
			price = amount
		}
	}
	if title == nil || duplicateTitle {
		return preview, imageRef
	}
	name := amazonText(title)
	if name == "" {
		return preview, imageRef
	}
	if preview.Name == "" {
		preview.Name = name
	}
	if preview.Price == "" && price != "" && !conflictingPrice {
		preview.Price, preview.Currency = price, "USD"
	}
	if imageRef == "" && image != nil && !duplicateImage {
		imageRef = imageLink(amazonAttr(image, "data-old-hires"))
		if imageRef == "" {
			imageRef = imageLink(amazonAttr(image, "src"))
		}
	}
	return preview, imageRef
}

func amazonElements(root *html.Node) func(func(*html.Node) bool) {
	return func(yield func(*html.Node) bool) {
		for node := root.FirstChild; node != nil; {
			skip := node.Type == html.ElementNode && amazonInert(node)
			if !skip && node.Type == html.ElementNode && !yield(node) {
				return
			}
			if !skip && node.FirstChild != nil {
				node = node.FirstChild
				continue
			}
			for node != root && node.NextSibling == nil {
				node = node.Parent
			}
			if node == root {
				return
			}
			node = node.NextSibling
		}
	}
}

func amazonInert(node *html.Node) bool {
	switch node.Data {
	case "script", "style", "template", "noscript":
		return true
	}
	return node.Namespace != ""
}

func amazonMainPrice(node *html.Node) bool {
	var price, scope bool
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Data == "del" || parent.Data == "s" || amazonClass(parent, "a-text-price") {
			return false
		}
		switch amazonAttr(parent, "id") {
		case "corePrice_feature_div", "corePriceDisplay_desktop_feature_div":
			scope = scope || price
		}
		price = price || amazonClass(parent, "a-price")
	}
	return scope
}

func amazonAttr(node *html.Node, key string) string {
	for _, attribute := range node.Attr {
		if attribute.Key == key && attribute.Namespace == "" {
			return attribute.Val
		}
	}
	return ""
}

func amazonClass(node *html.Node, class string) bool {
	for _, value := range strings.Fields(amazonAttr(node, "class")) {
		if value == class {
			return true
		}
	}
	return false
}

func amazonText(root *html.Node) string {
	var text strings.Builder
	for node := range root.Descendants() {
		if node.Type != html.TextNode {
			continue
		}
		for parent := node.Parent; parent != root; parent = parent.Parent {
			if amazonInert(parent) {
				return ""
			}
		}
		if text.Len()+len(node.Data) > 512 {
			return ""
		}
		text.WriteString(node.Data)
	}
	return nameText(text.String())
}
