package skills

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

func TestParseReadsTheFrontmatterShapesInTheWild(t *testing.T) {
	cases := map[string]struct {
		in                string
		name, description string
		internal          bool
		bodyStart         string
	}{
		"plain": {
			in:   "---\nname: my-skill\ndescription: What this skill does\n---\n\n# My Skill\nInstructions for the agent...",
			name: "my-skill", description: "What this skill does", bodyStart: "# My Skill",
		},
		"quoted": {
			in:   "---\nname: \"Reconcile: invoices\"\ndescription: 'Says when, not how'\n---\nBody",
			name: "Reconcile: invoices", description: "Says when, not how", bodyStart: "Body",
		},
		"folded": {
			in:   "---\nname: x\ndescription: >\n  a long line\n  folded onto one\n---\nBody",
			name: "x", description: "a long line folded onto one", bodyStart: "Body",
		},
		"internal": {
			in:   "---\nname: x\ndescription: d\nmetadata:\n  internal: true\n---\nBody",
			name: "x", description: "d", internal: true, bodyStart: "Body",
		},
		"crlf": {
			in:   "---\r\nname: x\r\ndescription: d\r\n---\r\nBody\r\n",
			name: "x", description: "d", bodyStart: "Body",
		},
	}
	for label, c := range cases {
		t.Run(label, func(t *testing.T) {
			d, err := Parse(c.in)
			if err != nil {
				t.Fatal(err)
			}
			if d.Name != c.name || d.Description != c.description || d.Internal != c.internal {
				t.Fatalf("got %+v", d)
			}
			if !strings.HasPrefix(d.Body, c.bodyStart) {
				t.Fatalf("body starts %q", d.Body)
			}
		})
	}
}

func TestParseRefusesWhatCannotBeServed(t *testing.T) {
	for label, in := range map[string]string{
		"no frontmatter": "# Just markdown",
		"unterminated":   "---\nname: x\ndescription: d\nBody",
		"no description": "---\nname: x\n---\nBody",
		"no name":        "---\ndescription: d\n---\nBody",
	} {
		if _, err := Parse(in); err == nil {
			t.Fatalf("%s: expected an error", label)
		}
	}
}

// TestShippedSkillsAreWithinLimits fails the build when a skill we ship
// would be refused at import: the description is read in every session.
func TestShippedSkillsAreWithinLimits(t *testing.T) {
	list, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < 15 {
		t.Fatalf("expected at least 15 shipped skills, found %d", len(list))
	}
	seen := map[string]bool{}
	for _, sk := range list {
		if seen[sk.Slug] {
			t.Fatalf("slug %q twice", sk.Slug)
		}
		seen[sk.Slug] = true
		if sk.Slug != Slug(sk.Slug) {
			t.Fatalf("slug %q is not tool-name safe", sk.Slug)
		}
		if len(sk.Description) > DescriptionMax || len(sk.Body) > BodyMax || sk.Body == "" {
			t.Fatalf("%s is outside the limits", sk.Slug)
		}
	}
	// The skills CLI reads the frontmatter with a strict YAML parser: an
	// unquoted colon in a description is a nested mapping to it and the
	// skill is skipped at install. Every shipped value is double-quoted.
	quoted := regexp.MustCompile(`(?m)^(name|description): ".*"$`)
	bare := regexp.MustCompile(`(?m)^(name|description): [^"]`)
	err = fs.WalkDir(content, "content", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, _ := content.ReadFile(p)
		head, _, _ := strings.Cut(string(raw)[4:], "\n---")
		if bare.MatchString(head) || len(quoted.FindAllString(head, -1)) != 2 {
			t.Fatalf("%s: name and description must be double-quoted for the skills CLI", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"postgres", "ssh", "kubernetes", "connect-your-agent", "private-network"} {
		if !seen[want] {
			t.Fatalf("missing shipped skill %q", want)
		}
	}
}

func TestSlugIsToolNameSafe(t *testing.T) {
	for in, want := range map[string]string{
		"Reconcile: Invoices!": "reconcile-invoices",
		"  Postgres  ":         "postgres",
		"déjà vu":              "d-j-vu",
	} {
		if got := Slug(in); got != want {
			t.Fatalf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPlausiblePathKeepsSkillsAndDropsFixtures(t *testing.T) {
	for p, want := range map[string]bool{
		"SKILL.md":                           true,
		"skills/postgres/SKILL.md":           true,
		"skills/.curated/x/SKILL.md":         true,
		"a/b/c/d/SKILL.md":                   false,
		"node_modules/pkg/skills/x/SKILL.md": false,
		"skills/x/test/SKILL.md":             false,
		"skills/x/README.md":                 false,
	} {
		if got := plausiblePath(p); got != want {
			t.Fatalf("plausiblePath(%q) = %v", p, got)
		}
	}
}
