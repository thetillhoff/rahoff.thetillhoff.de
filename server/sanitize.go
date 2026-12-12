package main

import (
	"strings"

	"golang.org/x/net/html"
)

// The preview in web/static/edit/richtext.js repeats this list.
var allowedTags = map[string]bool{
	"p": true, "br": true, "h2": true, "h3": true, "h4": true, "strong": true, "em": true, "u": true,
	"ul": true, "ol": true, "li": true, "a": true,
}

// Tags whose content is dropped, not only the tag.
var dropContent = map[string]bool{
	"script": true, "style": true, "iframe": true, "noscript": true,
	"object": true, "embed": true, "template": true, "textarea": true,
}

// sanitizeHTML keeps an allowlist of tags and drops every attribute except a checked href on links.
func sanitizeHTML(in string) string {
	z := html.NewTokenizer(strings.NewReader(in))
	var out strings.Builder
	var stack []string
	skip := ""
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		tok := z.Token()
		name := tok.Data
		switch tt {
		case html.TextToken:
			if skip == "" {
				out.WriteString(html.EscapeString(tok.Data))
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			if skip != "" {
				continue
			}
			if dropContent[name] {
				if tt == html.StartTagToken {
					skip = name
				}
				continue
			}
			if !allowedTags[name] {
				continue
			}
			if name == "br" {
				out.WriteString("<br>")
				continue
			}
			if name == "a" {
				href := safeHref(tok.Attr)
				if href == "" {
					continue
				}
				out.WriteString(`<a href="` + html.EscapeString(href) + `" rel="noopener">`)
			} else {
				out.WriteString("<" + name + ">")
			}
			stack = append(stack, name)
		case html.EndTagToken:
			if skip != "" {
				if name == skip {
					skip = ""
				}
				continue
			}
			if !allowedTags[name] || name == "br" {
				continue
			}
			idx := -1
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i] == name {
					idx = i
					break
				}
			}
			if idx < 0 {
				continue
			}
			for i := len(stack) - 1; i >= idx; i-- {
				out.WriteString("</" + stack[i] + ">")
			}
			stack = stack[:idx]
		}
	}
	for i := len(stack) - 1; i >= 0; i-- {
		out.WriteString("</" + stack[i] + ">")
	}
	return out.String()
}

func safeHref(attrs []html.Attribute) string {
	for _, a := range attrs {
		if a.Key != "href" {
			continue
		}
		v := strings.TrimSpace(a.Val)
		low := strings.ToLower(v)
		for _, prefix := range []string{"http://", "https://", "mailto:"} {
			if strings.HasPrefix(low, prefix) && !strings.ContainsAny(v, "\x00\r\n\t ") {
				return v
			}
		}
	}
	return ""
}
