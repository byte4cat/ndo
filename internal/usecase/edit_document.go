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
//	  Its description: the lines under a task indented by two spaces.
//	  - [ ] a checklist item of the description, not a task
//
//	## branch feature-x
//	- [/] task in progress <!-- id:<uuid> -->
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
  "- [ ] text" is pending, "- [/] text" is in progress, "- [x] text" is done;
  change the box to start, stop, complete or reopen a task.
  Delete a line to delete the task. Add a line without an id to add a task.
  Lines indented by two spaces under a task are its description;
  "- [ ]" there is a checklist item, not a task.
  Move a line to another section to change its branch; add a
  "## branch <name>" section for a branch that is not listed.
  Comments like this one are ignored. Save and quit to apply; quit without
  saving to change nothing.
-->`

var idMarker = regexp.MustCompile(`\s*<!--\s*id:([0-9a-fA-F-]{36})\s*-->\s*$`)

// descriptionIndent starts every description line in the document.
const descriptionIndent = "  "

// docItem is one task line of the document and the description under it.
type docItem struct {
	ID          domain.TaskID // empty for a line the person added
	Status      domain.TaskStatus
	Branch      domain.Branch
	Text        string
	Description string // normalized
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
			box, err := statusBox(t.Status())
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "- [%s] %s <!-- id:%s -->\n", box, t.Text, t.ID)
			writeDescription(&b, t.Description)
		}
	}
	return b.String(), nil
}

// writeDescription writes a description under its task line, indented;
// blank lines stay blank so editors do not strip them as trailing spaces.
func writeDescription(b *strings.Builder, description string) {
	if description == "" {
		return
	}
	for _, line := range strings.Split(description, "\n") {
		if line != "" {
			b.WriteString(descriptionIndent)
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
}

// isDescriptionLine reports whether raw, a line under a task, belongs to the
// task's description: it is indented and not blank.
func isDescriptionLine(raw string) bool {
	return (strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t")) && strings.TrimSpace(raw) != ""
}

// unindent removes the description indent: two spaces, or else one tab or space.
func unindent(raw string) string {
	if rest, ok := strings.CutPrefix(raw, descriptionIndent); ok {
		return rest
	}
	return raw[1:]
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
	// descriptions[i] collects the raw description lines of items[i].
	var descriptions [][]string
	seen := map[domain.TaskID]int{}
	inSection, inComment := false, false
	// inDescription is true from a task line until the next line that is
	// neither blank nor indented.
	inDescription := false
	var branch domain.Branch
	for i, raw := range strings.Split(text, "\n") {
		lineNo := i + 1
		line := strings.TrimSpace(raw)
		if inComment {
			inComment = !strings.Contains(line, "-->")
			continue
		}
		if inDescription {
			last := len(descriptions) - 1
			switch {
			case line == "":
				descriptions[last] = append(descriptions[last], "")
				continue
			case isDescriptionLine(raw):
				descriptions[last] = append(descriptions[last], unindent(strings.TrimRight(raw, "\r")))
				continue
			}
			inDescription = false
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
		descriptions = append(descriptions, nil)
		inDescription = true
	}
	if inComment {
		return nil, &lineError{line: strings.Count(text, "\n") + 1, reason: "comment \"<!--\" is never closed"}
	}
	for i := range items {
		items[i].Description = domain.NormalizeDescription(strings.Join(descriptions[i], "\n"))
	}
	return items, nil
}

// statusBox is what goes in a task line's box: the Obsidian Tasks marks,
// "/" for in progress.
func statusBox(s domain.TaskStatus) (string, error) {
	switch s {
	case domain.TaskStatus_Pending:
		return " ", nil
	case domain.TaskStatus_InProgress:
		return "/", nil
	case domain.TaskStatus_Done:
		return "x", nil
	default:
		return "", fmt.Errorf("unknown task status %q", s)
	}
}

func parseItem(line string) (docItem, error) {
	var item docItem
	switch {
	case strings.HasPrefix(line, "- [ ]"):
		item.Status = domain.TaskStatus_Pending
	case strings.HasPrefix(line, "- [/]"):
		item.Status = domain.TaskStatus_InProgress
	case strings.HasPrefix(line, "- [x]"), strings.HasPrefix(line, "- [X]"):
		item.Status = domain.TaskStatus_Done
	default:
		return docItem{}, fmt.Errorf("expected \"- [ ] text\", \"- [/] text\" or \"- [x] text\", got %q", line)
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

// The document `ndo edit <id>` opens for one task:
//
//	<title>
//
//	<description, as many lines as it has>
//
//	<!-- help -->

const taskEditHelp = `<!--
  The first line is the title, one line. The description starts after a
  blank line; leave it empty to remove it.
  Comments like this one are ignored. Save and quit to apply; quit without
  saving to change nothing.
-->`

func renderTaskDocument(t domain.Task) string {
	var b strings.Builder
	b.WriteString(t.Text)
	b.WriteString("\n\n")
	if t.HasDescription() {
		b.WriteString(t.Description)
		b.WriteString("\n\n")
	}
	b.WriteString(taskEditHelp)
	b.WriteString("\n")
	return b.String()
}

// docLine is a line of an edited document with its comments removed.
type docLine struct {
	number int // 1-based, in the edited document
	text   string
}

// stripComments removes "<!-- -->" comments. A line that held only comments
// is dropped, so a comment between description lines adds no blank line.
func stripComments(text string) ([]docLine, error) {
	var lines []docLine
	inComment, commentStart := false, 0
	for i, raw := range strings.Split(text, "\n") {
		raw = strings.TrimRight(raw, "\r")
		var kept strings.Builder
		hadComment := inComment
		rest := raw
		for rest != "" {
			if inComment {
				end := strings.Index(rest, "-->")
				if end < 0 {
					rest = ""
					break
				}
				rest = rest[end+len("-->"):]
				inComment = false
				continue
			}
			start := strings.Index(rest, "<!--")
			if start < 0 {
				kept.WriteString(rest)
				break
			}
			kept.WriteString(rest[:start])
			rest = rest[start+len("<!--"):]
			inComment, hadComment, commentStart = true, true, i+1
		}
		if hadComment && strings.TrimSpace(kept.String()) == "" {
			continue
		}
		lines = append(lines, docLine{number: i + 1, text: kept.String()})
	}
	if inComment {
		return nil, &lineError{line: commentStart, reason: "comment \"<!--\" is never closed"}
	}
	return lines, nil
}

// parseTaskDocument reads an edited one-task document: the title, then a
// blank line, then the description.
func parseTaskDocument(text string) (title, description string, err error) {
	lines, err := stripComments(text)
	if err != nil {
		return "", "", err
	}
	// The first line is the title even when blank: skipping blank lines
	// would make the description's first line the title.
	if len(lines) == 0 || strings.TrimSpace(lines[0].text) == "" {
		line := 1
		if len(lines) > 0 {
			line = lines[0].number
		}
		return "", "", &lineError{line: line, reason: "the title is empty"}
	}
	if title, err = normalizeTitle(lines[0].text); err != nil {
		return "", "", &lineError{line: lines[0].number, reason: err.Error()}
	}
	rest := lines[1:]
	if len(rest) > 0 && strings.TrimSpace(rest[0].text) != "" {
		return "", "", &lineError{line: rest[0].number,
			reason: "the title must be one line; leave a blank line before the description"}
	}
	texts := make([]string, 0, len(rest))
	for _, l := range rest {
		texts = append(texts, l.text)
	}
	return title, domain.NormalizeDescription(strings.Join(texts, "\n")), nil
}
