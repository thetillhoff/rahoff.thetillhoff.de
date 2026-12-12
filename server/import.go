package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"html"
	"io/fs"
	"strings"
)

//go:embed legacy
var legacyFiles embed.FS

// legacyContent is the content of the old website: the 7 rings with texts and photos.
func legacyContent() fs.FS {
	sub, err := fs.Sub(legacyFiles, "legacy")
	if err != nil {
		panic(err)
	}
	return sub
}

type legacyRing struct {
	Dir        string   `json:"dir"`
	Title      string   `json:"title"`
	Properties []string `json:"properties"`
	Paragraphs []string `json:"paragraphs"`
	Photos     []string `json:"photos"`
}

const greeting = `<h2>Hallo! Ich bin Rainer Hoffmann.</h2>` +
	`<p>Genie, Milliardär, Playboy, Philanthrop - halt stop, das war Tony Stark.</p>` +
	`<p>Trotzdem spiegelt sich eine Leidenschaft für Maschinenbau in meinen Hobbys wider: Als Goldschmied, Maler, Schreiner und durch mein selbstgebautes Elektroauto bin ich in meinem Umfeld bekannt als Künstler und Bastler.</p>` +
	`<p>Regelmäßig werde ich nach Bildern gefragt, oder jemand möchte einem anderen Menschen mit einem Schmuckstück eine Freude machen. Beides soll diese Webseite unterstützen.</p>` +
	`<p>Hier gibt es Bilder und Beschreibungen meiner Werke. Bei Interesse oder Fragen freue ich mich auf eine Nachricht.</p>`

// importLegacy fills an empty database with the content of the old website. It is meant to run once.
func (s *Store) importLegacy(ctx context.Context, content fs.FS) error {
	var pages int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pages`).Scan(&pages); err != nil {
		return err
	}
	if pages > 1 {
		return errors.New("the database already has pages: the import runs only on an empty database")
	}
	raw, err := fs.ReadFile(content, "legacy.json")
	if err != nil {
		return err
	}
	var manifest struct {
		Rings []legacyRing `json:"rings"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return err
	}

	category := func(parent int64, title string, visible bool) (Page, error) {
		p, err := s.createPage(ctx, parent, LayoutCategory, title)
		if err != nil {
			return p, err
		}
		if visible {
			err = s.setVisible(ctx, p.ID, true)
		}
		return p, err
	}
	schmuck, err := category(1, "Schmuck", true)
	if err != nil {
		return err
	}
	ringe, err := category(schmuck.ID, "Ringe", true)
	if err != nil {
		return err
	}
	for _, name := range []string{"Anhänger", "Halsketten"} {
		if _, err := category(schmuck.ID, name, false); err != nil {
			return err
		}
	}
	for _, name := range []string{"Bilder", "Skulpturen", "Elektroauto"} {
		if _, err := category(1, name, false); err != nil {
			return err
		}
	}
	for _, r := range manifest.Rings {
		if err := s.importRing(ctx, content, ringe.ID, r); err != nil {
			return err
		}
	}

	blocks, err := s.blocks(ctx, 1)
	if err != nil {
		return err
	}
	return s.updateBlock(ctx, blocks[0].ID, TextData{HTML: greeting})
}

func (s *Store) importRing(ctx context.Context, content fs.FS, parent int64, r legacyRing) error {
	p, err := s.createPage(ctx, parent, LayoutWerk, r.Title)
	if err != nil {
		return err
	}
	for _, name := range r.Photos {
		f, err := content.Open("photos/" + r.Dir + "/" + name)
		if err != nil {
			return err
		}
		_, err = s.addPhoto(ctx, p.ID, "gallery", f)
		f.Close()
		if err != nil {
			return err
		}
	}
	var execution, description strings.Builder
	if len(r.Properties) > 0 {
		execution.WriteString("<ul>")
		for _, prop := range r.Properties {
			execution.WriteString("<li>" + html.EscapeString(prop) + "</li>")
		}
		execution.WriteString("</ul>")
	}
	for _, para := range r.Paragraphs {
		description.WriteString("<p>" + html.EscapeString(para) + "</p>")
	}
	blocks, err := s.blocks(ctx, p.ID)
	if err != nil {
		return err
	}
	texts := []string{execution.String(), description.String()}
	for _, b := range blocks {
		if b.Type == BlockText {
			if err := s.updateBlock(ctx, b.ID, TextData{HTML: texts[0]}); err != nil {
				return err
			}
			texts = texts[1:]
		}
	}
	return s.setVisible(ctx, p.ID, true)
}
