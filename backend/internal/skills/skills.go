// Package skills holds the procedures an agent can load through the gateway:
// the ones shipped with Exorails, the parser for the SKILL.md format the open
// agent-skills ecosystem uses, and the GitHub import.
package skills

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

// Limits on what a skill may carry. The description is read in every
// session's tool list, so it is short; the body is read on demand.
const (
	NameMax        = 80
	DescriptionMax = 200
	BodyMax        = 32 << 10
	SlugMax        = 64
)

//go:embed content/*/SKILL.md
var content embed.FS

// Doc is a parsed SKILL.md: the frontmatter fields that matter and the body.
type Doc struct {
	Name        string
	Description string
	Body        string
	// Internal marks a skill its author hides from discovery.
	Internal bool
}

// Parse reads a SKILL.md. The frontmatter is a small YAML document; only
// name, description and metadata.internal are read, and a full YAML parser
// is not worth a dependency for that.
func Parse(md string) (Doc, error) {
	md = strings.ReplaceAll(md, "\r\n", "\n")
	if !strings.HasPrefix(md, "---\n") {
		return Doc{}, errors.New("no frontmatter")
	}
	rest := md[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return Doc{}, errors.New("unterminated frontmatter")
	}
	front, body := rest[:end], rest[end+4:]
	body = strings.TrimLeft(body, "\n")
	// The closing fence may be followed by a newline; drop one only.
	if i := strings.Index(body, "\n"); i >= 0 && strings.TrimSpace(body[:i]) == "" {
		body = body[i+1:]
	}

	var d Doc
	lines := strings.Split(front, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		// Folded and literal scalars: gather the indented lines that follow.
		if val == ">" || val == "|" || val == ">-" || val == "|-" {
			var parts []string
			for i+1 < len(lines) {
				next := lines[i+1]
				if strings.TrimSpace(next) != "" && len(next)-len(strings.TrimLeft(next, " ")) <= indent {
					break
				}
				parts = append(parts, strings.TrimSpace(next))
				i++
			}
			sep := " "
			if strings.HasPrefix(val, "|") {
				sep = "\n"
			}
			val = strings.TrimSpace(strings.Join(parts, sep))
		}
		val = unquote(val)
		switch {
		case indent == 0 && key == "name":
			d.Name = val
		case indent == 0 && key == "description":
			d.Description = val
		case indent > 0 && key == "internal":
			d.Internal = val == "true"
		}
	}
	d.Body = strings.TrimSpace(body)
	if d.Name == "" || d.Description == "" {
		return Doc{}, errors.New("frontmatter needs name and description")
	}
	return d, nil
}

func unquote(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

// Slug turns a skill name into a tool-name-safe slug.
func Slug(name string) string {
	s := ids.Slugify(name)
	if len(s) > SlugMax {
		s = strings.Trim(s[:SlugMax], "-")
	}
	return s
}

// Embedded returns the guides shipped with the code, one per directory
// under content/. The directory name is the slug: a connector type, or one
// of the two general ones. They are served by the gateway with the
// connector they teach and mirrored to the public repository; they are not
// catalogue rows.
func Embedded() ([]model.Skill, error) {
	var out []model.Skill
	err := fs.WalkDir(content, "content", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Base(p) != "SKILL.md" {
			return err
		}
		raw, err := content.ReadFile(p)
		if err != nil {
			return err
		}
		doc, err := Parse(string(raw))
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		slug := path.Base(path.Dir(p))
		if len(doc.Description) > DescriptionMax {
			return fmt.Errorf("%s: description is %d characters, the limit is %d", p, len(doc.Description), DescriptionMax)
		}
		if len(doc.Body) > BodyMax {
			return fmt.Errorf("%s: body is %d bytes, the limit is %d", p, len(doc.Body), BodyMax)
		}
		out = append(out, model.Skill{Source: model.SkillSourceExorails, Slug: slug, Name: doc.Name, Description: doc.Description, Body: doc.Body, Verified: true, Active: true, Sort: 10})
		return nil
	})
	return out, err
}
