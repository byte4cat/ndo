package usecase

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/byte4cat/ndo/internal/domain"
)

// The Markdown document `ndo edit` opens:
//
//	# ndo: <project name>
//	<!-- help -->
//
//	## shared
//	- [ ] pending task <!-- id:<uuid> -->
//
//	## branch feature-x
//	- [x] completed task <!-- id:<uuid> -->
//
// The inbox has a single "## inbox" section.

// docKind is which list a document holds.
type docKind int

const (
	// docKind_Project is a project's list, split into branch sections.
	docKind_Project docKind = iota
	// docKind_Inbox is the personal inbox, a single section.
	docKind_Inbox
)

// sectionKind is the kind of a "## " section.
type sectionKind int

const (
	// sectionKind_Shared holds tasks shared by every branch: "## shared".
	sectionKind_Shared sectionKind = iota
	// sectionKind_Branch holds one branch's tasks: "## branch <name>".
	sectionKind_Branch
	// sectionKind_Inbox holds the inbox: "## inbox".
	sectionKind_Inbox
)

// section is one "## " section of the document.
type section struct {
	kind   sectionKind
	branch domain.Branch // only for sectionKind_Branch
}

// branchHeaderPrefix starts the header of a sectionKind_Branch section.
const branchHeaderPrefix = "branch "

func (s section) header() (string, error) {
	switch s.kind {
	case sectionKind_Shared:
		return "shared", nil
	case sectionKind_Branch:
		return branchHeaderPrefix + string(s.branch), nil
	case sectionKind_Inbox:
		return "inbox", nil
	default:
		return "", fmt.Errorf("unknown section kind %d", s.kind)
	}
}

// taskBranch is the branch of the tasks listed in the section.
func (s section) taskBranch() (domain.Branch, error) {
	switch s.kind {
	case sectionKind_Shared, sectionKind_Inbox:
		return domain.Branch_Shared, nil
	case sectionKind_Branch:
		return s.branch, nil
	default:
		return "", fmt.Errorf("unknown section kind %d", s.kind)
	}
}

// parseSection reads a "## " header (without the "## ") of a document of kind.
func parseSection(header string, kind docKind) (section, error) {
	var s section
	switch {
	case header == "shared":
		s = section{kind: sectionKind_Shared}
	case header == "inbox":
		s = section{kind: sectionKind_Inbox}
	case strings.HasPrefix(header, branchHeaderPrefix):
		branch, err := validateBranchName(strings.TrimSpace(strings.TrimPrefix(header, branchHeaderPrefix)))
		if err != nil {
			return section{}, err
		}
		s = section{kind: sectionKind_Branch, branch: branch}
	default:
		return section{}, fmt.Errorf("unknown section %q (want \"shared\", \"branch <name>\" or \"inbox\")", header)
	}

	switch kind {
	case docKind_Project:
		if s.kind == sectionKind_Inbox {
			return section{}, fmt.Errorf("a project has no %q section; use `ndo edit --inbox` for the inbox", header)
		}
	case docKind_Inbox:
		if s.kind != sectionKind_Inbox {
			return section{}, fmt.Errorf("the inbox has only the \"inbox\" section, not %q", header)
		}
	default:
		return section{}, fmt.Errorf("unknown document kind %d", kind)
	}
	return s, nil
}

const editHelp = `<!--
  "- [ ] text" is pending, "- [x] text" is done.
  Delete a line to delete the task. Add a line without an id to add a task.
  Move a line to another section to change its branch; add a
  "## branch <name>" section for a branch that is not listed.
  Comments like this one are ignored. Save and quit to apply; quit without
  saving to change nothing.
-->`

var idMarker = regexp.MustCompile(`\s*<!--\s*id:([0-9a-fA-F-]{36})\s*-->\s*$`)

// docItem is one task line of the document.
type docItem struct {
	ID     domain.TaskID // empty for a line the person added
	Done   bool
	Branch domain.Branch
	Text   string
}

// docLayout is what the document shows.
type docLayout struct {
	Title    string
	Kind     docKind
	Branches []domain.Branch // branch sections of a project, after "shared"
}

func (l docLayout) sections() ([]section, error) {
	switch l.Kind {
	case docKind_Inbox:
		return []section{{kind: sectionKind_Inbox}}, nil
	case docKind_Project:
		sections := []section{{kind: sectionKind_Shared}}
		for _, b := range l.Branches {
			sections = append(sections, section{kind: sectionKind_Branch, branch: b})
		}
		return sections, nil
	default:
		return nil, fmt.Errorf("unknown document kind %d", l.Kind)
	}
}

func renderDocument(layout docLayout, tasks []domain.Task) (string, error) {
	sections, err := layout.sections()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# ndo: %s\n%s\n", layout.Title, editHelp)
	for _, s := range sections {
		header, err := s.header()
		if err != nil {
			return "", err
		}
		branch, err := s.taskBranch()
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "\n## %s\n\n", header)
		for _, t := range tasks {
			if t.Branch != branch {
				continue
			}
			box := " "
			if t.IsDone() {
				box = "x"
			}
			fmt.Fprintf(&b, "- [%s] %s <!-- id:%s -->\n", box, t.Text, t.ID)
		}
	}
	return b.String(), nil
}

// docBranches returns the branch sections to show: the current branch and
// every branch a task is on, sorted.
func docBranches(current domain.Branch, tasks []domain.Task) []domain.Branch {
	var branches []domain.Branch
	if !current.IsShared() {
		branches = append(branches, current)
	}
	for _, t := range tasks {
		if !t.Branch.IsShared() && !slices.Contains(branches, t.Branch) {
			branches = append(branches, t.Branch)
		}
	}
	slices.Sort(branches)
	return branches
}

// lineError is a malformed line in the edited document.
type lineError struct {
	line   int
	reason string
}

func (e *lineError) Error() string { return fmt.Sprintf("line %d: %s", e.line, e.reason) }

// parseDocument reads an edited document. known holds the ids the document
// was rendered with; an id outside it is an error.
func parseDocument(text string, kind docKind, known map[domain.TaskID]bool) ([]docItem, error) {
	var items []docItem
	seen := map[domain.TaskID]int{}
	inSection, inComment := false, false
	var branch domain.Branch
	for i, raw := range strings.Split(text, "\n") {
		lineNo := i + 1
		line := strings.TrimSpace(raw)
		if inComment {
			inComment = !strings.Contains(line, "-->")
			continue
		}
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "<!--"):
			inComment = !strings.Contains(line, "-->")
			continue
		case strings.HasPrefix(line, "# "):
			continue
		case strings.HasPrefix(line, "## "):
			s, err := parseSection(strings.TrimSpace(strings.TrimPrefix(line, "## ")), kind)
			if err != nil {
				return nil, &lineError{line: lineNo, reason: err.Error()}
			}
			if branch, err = s.taskBranch(); err != nil {
				return nil, err
			}
			inSection = true
			continue
		}

		item, err := parseItem(line)
		if err != nil {
			return nil, &lineError{line: lineNo, reason: err.Error()}
		}
		if !inSection {
			return nil, &lineError{line: lineNo, reason: "task before the first \"## \" section"}
		}
		if item.ID != "" {
			if !known[item.ID] {
				return nil, &lineError{line: lineNo, reason: fmt.Sprintf("unknown id %s; remove the id to add a new task", item.ID)}
			}
			if first, dup := seen[item.ID]; dup {
				return nil, &lineError{line: lineNo, reason: fmt.Sprintf("id %s is also on line %d", item.ID, first)}
			}
			seen[item.ID] = lineNo
		}
		item.Branch = branch
		items = append(items, item)
	}
	if inComment {
		return nil, &lineError{line: strings.Count(text, "\n") + 1, reason: "comment \"<!--\" is never closed"}
	}
	return items, nil
}

func parseItem(line string) (docItem, error) {
	var item docItem
	switch {
	case strings.HasPrefix(line, "- [ ]"):
	case strings.HasPrefix(line, "- [x]"), strings.HasPrefix(line, "- [X]"):
		item.Done = true
	default:
		return docItem{}, fmt.Errorf("expected \"- [ ] text\" or \"- [x] text\", got %q", line)
	}
	rest := line[len("- [ ]"):]
	if m := idMarker.FindStringSubmatchIndex(rest); m != nil {
		item.ID = domain.TaskID(strings.ToLower(rest[m[2]:m[3]]))
		rest = rest[:m[0]]
	}
	item.Text = strings.TrimSpace(rest)
	if item.Text == "" {
		return docItem{}, fmt.Errorf("task text is empty; delete the line to delete the task")
	}
	return item, nil
}
