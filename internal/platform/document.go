package platform

import (
	"encoding/json"
	"errors"
	"html"
	"net/url"
	"strings"
)

type Run struct {
	Text      string `json:"text"`
	Bold      bool   `json:"bold,omitempty"`
	Italic    bool   `json:"italic,omitempty"`
	Underline bool   `json:"underline,omitempty"`
	Strike    bool   `json:"strike,omitempty"`
	Link      string `json:"link,omitempty"`
}
type Block struct {
	Kind string `json:"kind"`
	Runs []Run  `json:"runs"`
}
type Document []Block

func Render(d Document) (string, error) {
	if len(d) < 1 || len(d) > 100 {
		return "", errors.New("Use 1 to 100 blocks")
	}
	var out strings.Builder
	total := 0
	for _, b := range d {
		tag := map[string]string{"paragraph": "p", "heading": "h2", "quote": "blockquote", "bullet": "p"}[b.Kind]
		if tag == "" {
			return "", errors.New("Unsupported block")
		}
		out.WriteString("<" + tag + ">")
		if b.Kind == "bullet" {
			out.WriteString("&#8226; ")
		}
		for _, r := range b.Runs {
			total += len(r.Text)
			if total > 50000 {
				return "", errors.New("Message exceeds 50000 bytes")
			}
			v := strings.ReplaceAll(html.EscapeString(r.Text), "\n", "<br>")
			if r.Bold {
				v = "<strong>" + v + "</strong>"
			}
			if r.Italic {
				v = "<em>" + v + "</em>"
			}
			if r.Underline {
				v = "<u>" + v + "</u>"
			}
			if r.Strike {
				v = "<s>" + v + "</s>"
			}
			if r.Link != "" {
				u, err := url.Parse(r.Link)
				if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
					return "", errors.New("Links must use HTTPS")
				}
				v = "<a href=\"" + html.EscapeString(r.Link) + "\" rel=\"noopener noreferrer\">" + v + "</a>"
			}
			out.WriteString(v)
		}
		out.WriteString("</" + tag + ">")
	}
	if total == 0 {
		return "", errors.New("Message is empty")
	}
	return out.String(), nil
}
func documentJSON(d Document) string { b, _ := json.Marshal(d); return string(b) }
