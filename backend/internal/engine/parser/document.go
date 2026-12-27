package parser

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
)

// NewHTMLDocumentNode 解析整页 HTML，并包装为可直接交给 EvalField 消费的根节点。
// 用于正文抓取场景：整页只有一个文档节点，字段规则（如 @css:.content@html）在根节点上求值。
func NewHTMLDocumentNode(body string) (RuleNode, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
	if err != nil {
		return RuleNode{}, err
	}
	if len(doc.Nodes) == 0 {
		return RuleNode{}, fmt.Errorf("empty html document")
	}
	return RuleNode{Kind: NodeHTML, docNode: doc.Nodes[0]}, nil
}

// NewReadingDocumentNode keeps explicitly configured JSON chapter data in
// its original format and leaves the normal HTML path unchanged.
func NewReadingDocumentNode(rule, body string) (RuleNode, error) {
	var puts []putEntry
	if mode, _ := detectFieldMode(takeLeadingPuts(strings.TrimSpace(rule), &puts)); mode == ModeJSON {
		raw := json.RawMessage(body)
		if !json.Valid(raw) {
			return RuleNode{}, fmt.Errorf("invalid json chapter document")
		}
		return RuleNode{Kind: NodeJSON, raw: raw}, nil
	}
	return NewHTMLDocumentNode(body)
}

func contentPagingImageLabel(link *goquery.Selection) string {
	if _, hidden := link.Attr("hidden"); hidden || strings.EqualFold(strings.TrimSpace(link.AttrOr("aria-hidden", "")), "true") {
		return ""
	}
	label, ambiguous := "", false
	link.ChildrenFiltered("img[alt]").Each(func(_ int, img *goquery.Selection) {
		if _, hidden := img.Attr("hidden"); hidden || strings.EqualFold(strings.TrimSpace(img.AttrOr("aria-hidden", "")), "true") {
			return
		}
		if alt := strings.TrimSpace(img.AttrOr("alt", "")); alt != "" {
			ambiguous = ambiguous || label != "" && label != alt
			label = alt
		}
	})
	if ambiguous {
		return ""
	}
	return label
}

// ContentPaginationLinks returns explicit next-page links for the service's URL checks.
func (n RuleNode) ContentPaginationLinks() []string {
	if n.Kind != NodeHTML || n.docNode == nil {
		return nil
	}
	var links []string
	goquery.NewDocumentFromNode(n.docNode).
		Find("a[rel~=next i][href], .prenext a[href], .bottem2 a[href], .page_chapter a[href]").
		Each(func(_ int, link *goquery.Selection) {
			for ancestor := link.Get(0).Parent; ancestor != nil; ancestor = ancestor.Parent {
				if ancestor.Type == html.ElementNode && ancestor.Namespace == "" && ancestor.Data == "template" {
					return
				}
			}
			label := strings.TrimSpace(contentPageLinkText(link.Get(0)))
			if label == "" {
				// Icon-only links can explicitly describe their navigation target.
				label = strings.TrimSpace(link.AttrOr("aria-label", ""))
			}
			if label == "" {
				label = contentPagingImageLabel(link)
			}
			// A section label is chapter navigation, not continuation,
			// even when the site marks it rel=next.
			navigationLabel := strings.Join(strings.Fields(label), " ")
			switch navigationLabel {
			case "下一章", "下章", "下一节", "下节", "下一節", "下節", "次の章", "다음 장":
				return
			}
			if strings.EqualFold(navigationLabel, "next chapter") || strings.EqualFold(navigationLabel, "next section") {
				return
			}
			next := label == "下一页" || label == "下页" || label == "下一頁" || label == "下頁" || navigationLabel == "次のページ" || navigationLabel == "다음 페이지" || strings.EqualFold(navigationLabel, "next page")
			if !next {
				for token := range strings.FieldsSeq(strings.ToLower(link.AttrOr("rel", ""))) {
					if token == "next" {
						next = true
						break
					}
				}
			}
			if next {
				links = append(links, link.AttrOr("href", ""))
			}
		})
	return links
}

// contentPageLinkText excludes inert native template descendants from the
// default navigation label without altering explicit source selectors.
func contentPageLinkText(root *html.Node) string {
	var label strings.Builder
	for node := root.FirstChild; node != nil; {
		if node.Type == html.TextNode {
			label.WriteString(node.Data)
		}
		if node.FirstChild != nil && !(node.Type == html.ElementNode && node.Namespace == "" && node.Data == "template") {
			node = node.FirstChild
			continue
		}
		for node != root && node.NextSibling == nil {
			node = node.Parent
		}
		if node == root {
			break
		}
		node = node.NextSibling
	}
	return label.String()
}
