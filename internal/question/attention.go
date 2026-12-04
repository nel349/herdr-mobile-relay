package question

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

type AttentionKind string

const (
	AttentionApproval AttentionKind = "approval"
	AttentionQuestion AttentionKind = "question"
	AttentionChat     AttentionKind = "chat"
	AttentionUnknown  AttentionKind = "unknown"
)

type Classification struct {
	Kind             AttentionKind
	Prompt           string
	Command          string
	Options          []string
	ApprovalFocus    int
	Interaction      *Interaction
	QuestionLayout   bool
	ApprovalIdentity string
	// Screen is, for a question the relay could not read, the end of the screen as the person
	// would see it (up to 12 lines, line breaks kept), so the phone can show what is asked.
	Screen         string
	approvalSource string
}

func ApprovalFingerprint(classification Classification) string {
	if classification.Kind != AttentionApproval || len(classification.Options) < 2 {
		return ""
	}
	if classification.ApprovalIdentity != "" {
		return classification.ApprovalIdentity
	}
	// A Claude dialog's queue count ("Read file 1 of 2") is shown but not part of what is asked.
	command, prompt := classification.Command, classification.Prompt
	if uncounted := claudeQueueCount.ReplaceAllString(command, ""); uncounted != command {
		if strings.HasPrefix(prompt, command) {
			prompt = uncounted + strings.TrimPrefix(prompt, command)
		}
		command = uncounted
	}
	encoded, err := json.Marshal(struct {
		Source  string   `json:"source,omitempty"`
		Prompt  string   `json:"prompt"`
		Command string   `json:"command"`
		Options []string `json:"options"`
	}{
		Source: stableApprovalSource(classification.approvalSource),
		Prompt: prompt, Command: command, Options: classification.Options,
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// A focus marker, the indentation that shifts with it, and trailing padding are
// presentation: the same dialog with the cursor on another row is the same
// approval and must hash to the same fingerprint. The marker class matches the
// one ompPlanFocusPattern accepts, including ASCII ">", and requires the same
// trailing space so quoted content like ">text" is left intact.
var approvalFocusSourcePattern = regexp.MustCompile(`(?m)^[ \t]*(?:[❯›>\x{f054}][ \t]+)?|[ \t]+$`)

func stableApprovalSource(source string) string {
	return approvalFocusSourcePattern.ReplaceAllString(source, "")
}

type approvalMenuRow struct {
	line  int
	focus bool
	label string
}

var (
	approvalFooterPattern = regexp.MustCompile(
		`(?i)(?:enter\s+(?:to\s+)?(?:select|confirm)|` +
			`(?:esc|escape)\s+(?:to\s+)?(?:cancel|reject|deny|exit)|` +
			`(?:↑/↓|up/down).*(?:navigate|select)|tab\s+to\s+(?:edit|amend))`,
	)
	normalPromptPattern      = regexp.MustCompile(`(?i)^\s*(?:(?:\[[a-z0-9_-]+\]|[a-z0-9_-]+)\s+)?[❯›>]\s*(?:$|(?:ask|describe|type|send|use)\b.*)$`)
	hermesPlaceholderPattern = regexp.MustCompile(
		`(?i)^\s*(?:(?:\[[a-z0-9_-]+\]|[a-z0-9_-]+)\s+)?[❯›>]\s*(?:` +
			`ask anything, or type / for commands(?:…|\.\.\.)|` +
			`summarize what's in this folder|` +
			`draft a reply to the last email in my inbox|` +
			`plan a feature, then build it step by step|` +
			`find and fix a failing test|` +
			`research this topic and write me a brief|` +
			`what changed in this repo recently\?|` +
			`turn these notes into a to-do list|` +
			`explain this error and how to fix it|` +
			`set a reminder or schedule a recurring task|` +
			`type / to browse commands, or ctrl\+p for the palette` +
			`)\s*$`,
	)
	hermesApprovalPromptPattern = regexp.MustCompile(`(?i)^\s*⚠\x{fe0f}?(?:\s+[❯›>])?\s*$`)
	hermesSpinnerLinePattern    = regexp.MustCompile(
		`^\s*💻\s+.+\(\s*(?:\d+(?:\.\d+)?s|\d+m\d+s)(?:\s*·\s*[↓↑]\s+\S+\s+tok)?\)\s*$`,
	)
	hermesStatusLinePattern = regexp.MustCompile(`^\s*⚕\s+\S+(?:\s+(?:│|·)\s*.*)?\s*$`)
	statusFooterPattern     = regexp.MustCompile(
		`(?i)(?:\bcontext\s+\d+%\s+used\b|\bctx\s*:?\s*(?:\d+%|-+)|` +
			`\?\s+for\s+shortcuts|\b(?:manual|plan)\s+mode\b|` +
			`\b(?:shift\+tab|ctrl\+|cmd\+)|\b\d+\s+agents?\b)`,
	)
	ompPlanMenuPattern         = regexp.MustCompile(`(?i)^plan mode\s*[-–—]\s*next step$`)
	ompToolApprovalPattern     = regexp.MustCompile(`(?i)^╭[─━═\s]*allow tool:\s*\S`)
	ompPlanFocusPattern        = regexp.MustCompile(`^[❯›>\x{f054}]\s+`)
	ompInputHeaderPattern      = regexp.MustCompile(`^╭[─━═]{2}.*╮$`)
	ompInputFooterPattern      = regexp.MustCompile(`^╰[─━═].*[─━═]╯$`)
	openCodeInputPromptPattern = regexp.MustCompile(`(?i)\bask anything\.\.\.`)
	contextUsageStatusPattern  = regexp.MustCompile(`(?i)\d+(?:\.\d+)?%/\d+[km]\b`)
	terminalRulePattern        = regexp.MustCompile(`^[─━═_—]{8,}$`)
)

// Classify determines what, if anything, the live control region is asking
// the user to do. A blocked agent status is deliberately not an input.
func Classify(text, agent string) Classification {
	return ClassifyWith(text, agent, nil)
}

// ClassifyWith is Classify with the agent's record at hand, so a question is
// told by what the agent asked rather than by how its screen draws it.
func ClassifyWith(text, agent string, record Record) Classification {
	if isAgyAgent(agent) {
		// ANSI styling can precede or split the focus marker and menu number.
		// Normalize only after removing it, before any dialog parser runs.
		text = ansiPattern.ReplaceAllString(text, "")
		text = agyMenuFocusPattern.ReplaceAllString(text, "${1}❯ ${2}")
		text = agyJoinWrappedChoices(text)
	}
	structuredControls := Supports(agent)
	inputReady := normalInputPrompt(text, agent)
	if !structuredControls && !inputReady {
		return Classification{
			Kind:   AttentionUnknown,
			Prompt: compact(PaneSummary(text), 500),
			Screen: screenTail(PaneSummary(text), 1500),
		}
	}
	if structuredControls {
		if interaction := ParseWith(text, agent, record); interaction != nil {
			return Classification{
				Kind:           AttentionQuestion,
				Prompt:         interaction.Question,
				Command:        interaction.Question,
				Interaction:    interaction,
				QuestionLayout: true,
			}
		}
		if options, focus, command := liveApprovalDetails(text, agent); len(options) > 0 {
			summaryLines := approvalSummaryLines(text, agent)
			if asked := claudeTrustAsks(cleanLines(text)); asked != nil && (strings.Contains(strings.ToLower(agent), "claude") || isAgyAgent(agent)) {
				// The agent's own words for the trust question, not the screen around it: the
				// same wherever the pointer is.
				summaryLines = asked
			}
			if command == "" && strings.Contains(strings.ToLower(agent), "claude") {
				if dialog := claudeDialogLines(text); dialog != nil {
					command = claudeDialogCommand(dialog)
				}
			}
			if command == "" && isAgyAgent(agent) {
				command = agyRequestedCommand(cleanLines(text))
			}
			if command == "" {
				command = approvalCommand(summaryLines)
			}
			return Classification{
				Kind:           AttentionApproval,
				Prompt:         approvalPrompt(summaryLines),
				Command:        compact(command, 240),
				Options:        options,
				ApprovalFocus:  focus,
				approvalSource: approvalDialogSource(text, agent),
			}
		}
	}
	if inputReady {
		response := LatestCompletedResponse(text)
		if response == "" {
			response = PaneSummary(text)
		}
		return Classification{
			Kind:   AttentionChat,
			Prompt: response,
		}
	}
	return Classification{
		Kind:   AttentionUnknown,
		Prompt: compact(PaneSummary(text), 500),
		Screen: screenTail(PaneSummary(text), 1500),
	}
}

// screenTail keeps the end of a screen, whole lines, within limit characters.
func screenTail(screen string, limit int) string {
	lines := strings.Split(screen, "\n")
	size := 0
	for index := len(lines) - 1; index >= 0; index-- {
		size += len([]rune(lines[index])) + 1
		if size > limit {
			return strings.Join(lines[index+1:], "\n")
		}
	}
	return screen
}

func approvalSummaryLines(text, agent string) []string {
	normalized := strings.ToLower(agent)
	if strings.Contains(normalized, "claude") {
		if dialog := claudeDialogLines(text); dialog != nil {
			return claudeSummaryLines(dialog)
		}
	}
	isHermes := strings.Contains(normalized, "hermes")
	isAgy := isAgyAgent(normalized)
	if !isHermes && !isAgy {
		return paneSummaryLines(text)
	}
	// Remove volatile chrome before applying the summary tail limit. A repaint
	// must not evict stable dialog content from the fingerprint inputs.
	filtered := make([]string, 0)
	for _, line := range cleanLines(text) {
		if line == "" || chromePattern.MatchString(line) ||
			promptSkipPattern.MatchString(line) ||
			isHermes && hermesApprovalChromeLine(line) ||
			isAgy && agyStatusLinePattern.MatchString(line) {
			continue
		}
		if match := menuPattern.FindStringSubmatch(line); match != nil {
			label := compact(match[3], 500)
			if isHermes && hermesApprovalAuxiliaryOption(label) {
				continue
			}
			// Menu focus and the native number-column padding are presentation.
			line = strings.TrimSpace(match[2] + ". " + label)
		}
		filtered = append(filtered, line)
	}
	if len(filtered) > 12 {
		filtered = filtered[len(filtered)-12:]
	}
	return filtered
}

// Claude Code opens a permission dialog with a full-width rule and draws its
// title, what it will do, the question and the choices under that rule. Above
// it is the conversation: the user's own message, whose "❯" reads as a
// command, and the tool line, whose "⏺" blinks. Reading past the rule takes
// the message for the request, and the blink changes the fingerprint between
// asking and answering, so the answer is refused as stale.
func claudeDialogLines(text string) []string {
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	menuLines := make([]string, len(rawLines))
	for index, line := range rawLines {
		menuLines[index] = cleanCodexLine(line)
	}
	rows := latestApprovalMenu(menuLines)
	if len(rows) < 2 {
		return nil
	}
	floor := latestCompletedTurnLine(cleanLines(text))
	for index := rows[0].line - 1; index > floor; index-- {
		if terminalRulePattern.MatchString(strings.TrimSpace(menuLines[index])) {
			return menuLines[index+1 : rows[len(rows)-1].line+1]
		}
	}
	return nil
}

// The dashed rules between a dialog's parts mark where what it would do starts
// and ends, which the app reads, so each is kept, but as a short run: at full
// width two of them fill most of the summary. The focus marker on a choice is
// presentation, left out so moving the cursor leaves the summary the same.
var claudeDashedRulePattern = regexp.MustCompile(`^[╌┄┈]+$`)

const claudeShortRule = "╌╌╌"

// claudeQueueCount is where Claude Code puts a dialog in a queue of them, after its title ("Read
// file    1 of 2"). It is drawn once the next one is queued, so it can appear under an approval
// already on the phone.
var claudeQueueCount = regexp.MustCompile(`\s+\d+ of \d+\s*$`)

// claudeUncounted is a dialog without the queue count on its title: the same approval, whether the
// next one has been queued yet or not.
func claudeUncounted(dialog []string) []string {
	for index, line := range dialog {
		if strings.TrimSpace(line) == "" {
			continue
		}
		uncounted := append([]string(nil), dialog...)
		uncounted[index] = claudeQueueCount.ReplaceAllString(line, "")
		return uncounted
	}
	return dialog
}

// What a Claude dialog asks, in its own words: its question when that names
// the thing ("Do you want to create notes.md?"), otherwise its title ("Read
// file", "Bash command"), since "Do you want to proceed?" says nothing.
func claudeDialogCommand(dialog []string) string {
	title := ""
	for _, line := range dialog {
		line = strings.TrimSpace(line)
		if line == "" || claudeDashedRulePattern.MatchString(line) {
			continue
		}
		if title == "" {
			title = line
		}
		if strings.HasPrefix(strings.ToLower(line), "do you want to") && !promptSkipPattern.MatchString(line) {
			return line
		}
	}
	return title
}

// claudeGutter is the bar Claude Code draws down the left of a part of a dialog, such as a long
// command or auto mode's note: drawing, not words.
var claudeGutter = regexp.MustCompile(`^│(?:\s|$)`)

// claudeTip is advice Claude Code prints in a dialog ("Tip: auto mode handles these prompts for
// you"), about Claude Code, not about what is asked.
var claudeTip = regexp.MustCompile(`^Tip:\s`)

func claudeSummaryLines(dialog []string) []string {
	lines := make([]string, 0, len(dialog))
	for _, line := range dialog {
		line = strings.TrimSpace(claudeGutter.ReplaceAllString(strings.TrimSpace(line), ""))
		if line == "" || claudeTip.MatchString(line) || chromePattern.MatchString(line) || promptSkipPattern.MatchString(line) {
			continue
		}
		if claudeDashedRulePattern.MatchString(line) {
			line = claudeShortRule
		}
		if match := menuPattern.FindStringSubmatch(line); match != nil {
			line = match[2] + ". " + compact(match[3], 500)
		}
		lines = append(lines, line)
	}
	return lines
}

// An approval summary's room: what the phone's card shows, the whole of a long command as far as
// it fits, since a cut command is one that cannot be judged from the phone.
const (
	// Any other summary: the screen's last lines, kept to what names the wait.
	plainSummaryLimit = 500
	summaryLimit      = 2000
	// What may sit above a dialog's dashed rules (its title and what it says it does), and below
	// them (a note such as auto mode's, and the choices), so the part between keeps the rest.
	summaryHeadLimit = 300
	summaryTailLimit = 400
)

// approvalPrompt is an approval's summary within summaryLimit. A Claude dialog keeps its whole
// shape, the words above, what it would do between its two dashed rules, and the words below,
// and only what it would do is shortened: the app finds that part by the two rules, so neither
// may be cut away. Any other summary keeps its last twelve lines, the part nearest the choices.
func approvalPrompt(lines []string) string {
	first, second := -1, -1
	for index, line := range lines {
		if line != claudeShortRule {
			continue
		}
		if first < 0 {
			first = index
		} else {
			second = index
			break
		}
	}
	if second < 0 {
		if len(lines) > 12 {
			lines = lines[len(lines)-12:]
		}
		return compact(strings.Join(lines, "\n"), plainSummaryLimit)
	}
	head := shortened(compact(strings.Join(lines[:first], " "), -1), summaryHeadLimit)
	tail := shortened(compact(strings.Join(lines[second+1:], " "), -1), summaryTailLimit)
	room := summaryLimit - len([]rune(head)) - len([]rune(tail)) - 2*len([]rune(claudeShortRule)) - 4
	between := shortened(compact(strings.Join(lines[first+1:second], " "), -1), room)
	return strings.TrimSpace(strings.Join([]string{head, claudeShortRule, between, claudeShortRule, tail}, " "))
}

// shortened ends text that runs past limit runes with an ellipsis, within the limit.
func shortened(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	if limit < 1 {
		return ""
	}
	return strings.TrimSpace(string(runes[:limit-1])) + "…"
}

func hermesApprovalChromeLine(line string) bool {
	return hermesApprovalPromptPattern.MatchString(line) ||
		hermesSpinnerLinePattern.MatchString(line) ||
		hermesStatusLinePattern.MatchString(line) ||
		approvalFooterPattern.MatchString(line)
}

func hermesApprovalAuxiliaryOption(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "show full command", "view full command":
		return true
	default:
		return false
	}
}

func hermesApprovalRows(rows []approvalMenuRow) ([]approvalMenuRow, int, bool) {
	focus := 0
	for index, row := range rows {
		if row.focus {
			// Keep the native row index even when a trailing auxiliary action
			// is omitted from the consent choices. The dispatcher must still
			// navigate away from that action before pressing Enter.
			focus = index
			break
		}
	}
	for len(rows) > 0 && hermesApprovalAuxiliaryOption(rows[len(rows)-1].label) {
		rows = rows[:len(rows)-1]
	}
	if len(rows) < 2 || !approvalLabels(rows) {
		return nil, 0, false
	}
	return rows, focus, true
}

func liveApprovalDetails(text, agent string) ([]string, int, string) {
	normalized := strings.ToLower(agent)
	if strings.Contains(normalized, "opencode") {
		return nil, 0, ""
	}
	lines := cleanLines(text)
	if ompAskAgent(normalized) {
		if options, focus, command := ompToolApprovalDetails(lines); len(options) > 0 {
			return options, focus, command
		}
		options, focus := ompPlanApprovalDetails(lines)
		return options, focus, ""
	}
	if strings.Contains(normalized, "claude") || isAgyAgent(normalized) {
		if options, focus, command := claudeTrustDetails(lines); len(options) > 0 {
			return options, focus, command
		}
	}
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	menuLines := make([]string, len(rawLines))
	for index, line := range rawLines {
		menuLines[index] = cleanCodexLine(line)
	}
	rows := latestApprovalMenu(menuLines)
	if len(rows) < 2 {
		return nil, 0, ""
	}
	menuEnd := rows[len(rows)-1].line
	isHermes := strings.Contains(normalized, "hermes")
	focus := 0
	if isHermes {
		var ok bool
		rows, focus, ok = hermesApprovalRows(rows)
		if !ok {
			return nil, 0, ""
		}
	} else if !approvalLabels(rows) {
		return nil, 0, ""
	}

	latestCompleted := latestCompletedTurnLine(lines)
	if rows[0].line <= latestCompleted {
		return nil, 0, ""
	}

	headerStart := latestCompleted + 1
	if candidate := rows[0].line - 16; candidate > headerStart {
		headerStart = candidate
	}
	header := strings.Join(lines[headerStart:rows[0].line], "\n")
	if !approvalHeader(normalized, header) {
		return nil, 0, ""
	}
	if newerOutputAfterMenu(menuLines, menuEnd, normalized) {
		return nil, 0, ""
	}

	options := make([]string, 0, len(rows))
	for _, row := range rows {
		options = append(options, row.label)
		if !isHermes && row.focus {
			focus = len(options) - 1
		}
	}
	return options, focus, ""
}

func approvalDialogSource(text, agent string) string {
	normalized := strings.ToLower(agent)
	if strings.Contains(normalized, "opencode") {
		return ""
	}
	if ompAskAgent(normalized) {
		lines := cleanLines(text)
		if header := lastLineMatching(lines, ompToolApprovalPattern); header >= 0 {
			for end := header + 1; end < len(lines); end++ {
				if strings.HasPrefix(lines[end], "╰") {
					return strings.Join(lines[header:end+1], "\n")
				}
			}
		}
		header := lastLineMatching(lines, ompPlanMenuPattern)
		if header < 0 {
			return ""
		}
		for end := header + 1; end < len(lines); end++ {
			if lines[end] == "" || ompBorderLine(lines[end]) {
				return strings.Join(lines[header:end], "\n")
			}
		}
		return ""
	}
	if isAgyAgent(normalized) {
		// agy's trust question, like Claude's below: its folder and its choices.
		if options, _, command := claudeTrustDetails(cleanLines(text)); len(options) > 0 {
			return command + "\n" + strings.Join(options, "\n")
		}
	}
	if strings.Contains(normalized, "claude") {
		// The trust question is the same question wherever the pointer is: its folder and its
		// choices, nothing drawn around them.
		if options, _, command := claudeTrustDetails(cleanLines(text)); len(options) > 0 {
			return command + "\n" + strings.Join(options, "\n")
		}
		if dialog := claudeDialogLines(text); dialog != nil {
			return strings.Join(claudeUncounted(dialog), "\n")
		}
	}
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	menuLines := make([]string, len(rawLines))
	for index, line := range rawLines {
		menuLines[index] = cleanCodexLine(line)
	}
	rows := latestApprovalMenu(menuLines)
	if len(rows) < 2 {
		return ""
	}
	end := rows[len(rows)-1].line
	if strings.Contains(normalized, "hermes") {
		var ok bool
		rows, _, ok = hermesApprovalRows(rows)
		if !ok {
			return ""
		}
		end = rows[len(rows)-1].line
	}
	headerStart := latestCompletedTurnLine(cleanLines(text)) + 1
	if candidate := rows[0].line - 16; candidate > headerStart {
		headerStart = candidate
	}
	return strings.Join(menuLines[headerStart:end+1], "\n")
}

// The status block under a live dialog is at most this many non-empty lines.
const maxTrailingStatusLines = 6

func ompDialogContentRow(row string) bool {
	return row != "" && !ompBorderLine(row) && !approvalFooterPattern.MatchString(row)
}

func lastLineMatching(lines []string, pattern *regexp.Regexp) int {
	for index := len(lines) - 1; index >= 0; index-- {
		if pattern.MatchString(lines[index]) {
			return index
		}
	}
	return -1
}

// ompToolApprovalDetails detects the OMP tool-approval dialog ("Allow tool: bash"), which
// uses a titled border box with unnumbered focus-marker rows. It also returns the
// dialog's own "Command: ..." value so approvalCommand's prompt-glyph scan is not needed.
func ompToolApprovalDetails(lines []string) ([]string, int, string) {
	header := lastLineMatching(lines, ompToolApprovalPattern)
	if header < 0 {
		return nil, 0, ""
	}
	end := -1
	for index := header + 1; index < len(lines); index++ {
		if strings.HasPrefix(lines[index], "╰") {
			end = index
			break
		}
	}
	if end < 0 {
		return nil, 0, ""
	}
	// A live dialog sits directly above the status line; a completed-turn
	// line or more trailing content means the box already scrolled into
	// history and must not re-approve.
	if latestCompletedTurnLine(lines) > end {
		return nil, 0, ""
	}
	trailing := 0
	for _, line := range lines[end+1:] {
		if line != "" {
			trailing++
		}
	}
	if trailing > maxTrailingStatusLines {
		return nil, 0, ""
	}
	rows := lines[header+1 : end]
	command := ""
	commandEnd := -1
	for index, row := range rows {
		if strings.HasPrefix(strings.ToLower(row), "command:") {
			command = strings.TrimSpace(row[len("command:"):])
			for commandEnd = index; commandEnd+1 < len(rows); commandEnd++ {
				next := rows[commandEnd+1]
				if !ompDialogContentRow(next) || ompPlanFocusPattern.MatchString(next) {
					break
				}
				// continuation row of a command wider than the dialog box
				command += " " + next
			}
			break
		}
	}
	marker := lastLineMatching(rows, ompPlanFocusPattern)
	if marker < 0 {
		return nil, 0, ""
	}
	// Options are the contiguous run of rows around the focus marker; detail
	// rows (Command:, Path:, wrapped values) sit in their own blank-delimited
	// blocks above it.
	start, stop := marker, marker
	for start-1 > commandEnd && ompDialogContentRow(rows[start-1]) {
		start--
	}
	for stop+1 < len(rows) && ompDialogContentRow(rows[stop+1]) {
		stop++
	}
	// A run not blank- or border-delimited above means detail rows rendered
	// flush against the controls; refuse rather than emit a mis-indexed menu.
	if start > 0 && rows[start-1] != "" && !ompBorderLine(rows[start-1]) {
		return nil, 0, ""
	}
	options := make([]string, 0, stop-start+1)
	focus := 0
	for index := start; index <= stop; index++ {
		row := rows[index]
		if m := ompPlanFocusPattern.FindString(row); m != "" {
			focus = len(options)
			row = strings.TrimSpace(strings.TrimPrefix(row, m))
		}
		options = append(options, compact(row, 500))
	}
	if len(options) < 2 || !approvalLabels([]approvalMenuRow{
		{label: options[0]}, {label: options[len(options)-1]},
	}) {
		return nil, 0, ""
	}
	if command == "" {
		// No Command: row (write/edit dialogs): the detail rows above the
		// options describe the action better than any pane-wide fallback.
		details := make([]string, 0, start)
		for _, row := range rows[:start] {
			if ompDialogContentRow(row) {
				details = append(details, row)
			}
		}
		command = strings.Join(details, " ")
	}
	return options, focus, command
}

// ompPlanApprovalDetails detects the OMP plan-review action menu, which uses
// unnumbered focus-marker rows instead of the shared numbered approval menus.
func ompPlanApprovalDetails(lines []string) ([]string, int) {
	header := -1
	for index, line := range lines {
		if ompPlanMenuPattern.MatchString(line) {
			header = index
		}
	}
	if header < 0 {
		return nil, 0
	}
	options := make([]string, 0, 4)
	focus := 0
	end := -1
	for index := header + 1; index < len(lines); index++ {
		line := lines[index]
		if line == "" || ompBorderLine(line) {
			end = index
			break
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "continue with") || strings.HasPrefix(line, "↳") {
			continue
		}
		if marker := ompPlanFocusPattern.FindString(line); marker != "" {
			focus = len(options)
			line = strings.TrimSpace(strings.TrimPrefix(line, marker))
		}
		options = append(options, compact(line, 500))
	}
	if end < 0 || len(options) < 2 {
		return nil, 0
	}
	for _, line := range lines[end:] {
		if line == "" || ompBorderLine(line) ||
			strings.ContainsRune(line, '·') ||
			strings.Contains(strings.ToLower(line), "scroll") {
			continue
		}
		return nil, 0
	}
	return options, focus
}

func latestApprovalMenu(lines []string) []approvalMenuRow {
	var runs [][]approvalMenuRow
	var current []approvalMenuRow
	expected := 1
	flush := func() {
		if len(current) > 0 {
			runs = append(runs, current)
		}
		current = nil
		expected = 1
	}
	for index, line := range lines {
		match := menuPattern.FindStringSubmatch(line)
		if match == nil {
			if len(current) > 0 && line != "" && !approvalContinuation(line) {
				flush()
			}
			continue
		}
		number, _ := strconv.Atoi(match[2])
		label := compact(match[3], 500)
		switch {
		case number == 1:
			flush()
			current = []approvalMenuRow{{line: index, focus: match[1] != "", label: label}}
			expected = 2
		case len(current) > 0 && number == expected:
			current = append(current, approvalMenuRow{line: index, focus: match[1] != "", label: label})
			expected++
		default:
			flush()
		}
	}
	flush()
	for index := len(runs) - 1; index >= 0; index-- {
		if len(runs[index]) < 2 {
			continue
		}
		focused := false
		for _, row := range runs[index] {
			focused = focused || row.focus
		}
		if focused {
			return runs[index]
		}
	}
	return nil
}

func approvalContinuation(line string) bool {
	lower := strings.ToLower(line)
	return strings.HasPrefix(line, " ") ||
		approvalFooterPattern.MatchString(line) ||
		strings.Contains(lower, "esc to cancel")
}

func approvalHeader(agent, header string) bool {
	lower := strings.ToLower(header)
	switch {
	case strings.Contains(agent, "hermes"):
		return strings.Contains(lower, "dangerous command") ||
			strings.Contains(lower, "permission required") ||
			strings.Contains(lower, "allow once") ||
			strings.Contains(lower, "allow for this session")
	case strings.Contains(agent, "codex"):
		return (strings.Contains(lower, "would you like to") ||
			strings.Contains(lower, "do you want to") ||
			strings.Contains(lower, "implement this plan") ||
			strings.Contains(lower, "approve all pending") ||
			strings.Contains(lower, "requested permission") ||
			strings.Contains(lower, "approve") &&
				(strings.Contains(lower, "subagent") ||
					strings.Contains(lower, "pending") ||
					strings.Contains(lower, "permission"))) &&
			(strings.Contains(lower, "run") ||
				strings.Contains(lower, "proceed") ||
				strings.Contains(lower, "permission") ||
				strings.Contains(lower, "subagent") ||
				strings.Contains(lower, "agent") ||
				strings.Contains(lower, "plan") ||
				strings.Contains(lower, "command") ||
				strings.Contains(lower, "tool"))
	case strings.Contains(agent, "claude"):
		return strings.Contains(lower, "do you want to proceed") ||
			strings.Contains(lower, "would you like to proceed") ||
			strings.Contains(lower, "do you want to") &&
				(strings.Contains(lower, "create") ||
					strings.Contains(lower, "edit") ||
					strings.Contains(lower, "delete") ||
					strings.Contains(lower, "run")) ||
			strings.Contains(lower, "allow") &&
				(strings.Contains(lower, "permission") ||
					strings.Contains(lower, "tool") ||
					strings.Contains(lower, "command") ||
					strings.Contains(lower, "action")) ||
			(strings.Contains(lower, "needs your permission") ||
				strings.Contains(lower, "requested permission")) &&
				(strings.Contains(lower, "tool") ||
					strings.Contains(lower, "bash") ||
					strings.Contains(lower, "command") ||
					strings.Contains(lower, "action"))
	case isAgyAgent(agent):
		return strings.Contains(lower, "requesting permission for") ||
			strings.Contains(lower, "run this command?") ||
			strings.Contains(lower, "do you want to proceed")
	case strings.Contains(agent, "qoder"):
		return strings.Contains(lower, "permission required") &&
			(strings.Contains(lower, "apply this change") ||
				strings.Contains(lower, "tool:") ||
				strings.Contains(lower, "file:")) ||
			strings.Contains(lower, "would you like to proceed") &&
				(strings.Contains(lower, "ready to execute") ||
					strings.Contains(lower, "plan approval")) ||
			strings.Contains(lower, "allow") &&
				(strings.Contains(lower, "action") ||
					strings.Contains(lower, "command") ||
					strings.Contains(lower, "tool"))
	default:
		return false
	}
}

func approvalLabels(rows []approvalMenuRow) bool {
	first := strings.ToLower(rows[0].label)
	last := strings.ToLower(rows[len(rows)-1].label)
	positive := regexp.MustCompile(`\b(?:yes|allow|approve|proceed|trust)\b`).MatchString(first)
	negative := regexp.MustCompile(`\b(?:no|deny|reject|cancel|exit)\b`).MatchString(last)
	return positive && negative
}

// Hermes keeps the guard explanation below the numbered choices inside the
// same bordered panel. Treat that bounded tail as dialog content, not newer
// output; anything after its closing border still has to be recognized as
// stable spinner/status chrome.
func hermesApprovalTailEnd(lines []string, lastMenuLine int) int {
	const maxTailLines = 8
	limit := lastMenuLine + 1 + maxTailLines
	if limit > len(lines) {
		limit = len(lines)
	}
	for index := lastMenuLine + 1; index < limit; index++ {
		if strings.HasPrefix(strings.TrimSpace(lines[index]), "╰") &&
			chromePattern.MatchString(lines[index]) {
			return index
		}
	}
	return lastMenuLine
}

func newerOutputAfterMenu(lines []string, lastMenuLine int, agent string) bool {
	hermesTailEnd := lastMenuLine
	if strings.Contains(agent, "hermes") {
		hermesTailEnd = hermesApprovalTailEnd(lines, lastMenuLine)
	}
	for index := lastMenuLine + 1; index < len(lines); index++ {
		line := lines[index]
		if index <= hermesTailEnd ||
			line == "" || chromePattern.MatchString(line) || approvalFooterPattern.MatchString(line) {
			continue
		}
		if strings.Contains(agent, "hermes") && hermesApprovalChromeLine(line) {
			continue
		}
		if isAgyAgent(agent) && agyStatusLinePattern.MatchString(line) {
			continue
		}
		// A named Claude session ends the rule under its dialog with the name, and its
		// task panel may follow, as under its input, each line indented by two spaces.
		if strings.Contains(agent, "claude") && (claudeSessionRulePattern.MatchString(line) || claudeTaskPanelPattern.MatchString(strings.TrimSpace(line))) {
			continue
		}
		if strings.Contains(agent, "qoder") && qoderApprovalTailLine(line) {
			continue
		}
		return true
	}
	return false
}

func qoderApprovalTailLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if strings.EqualFold(trimmed, "Ctrl+X to edit plan") {
		return true
	}
	if !strings.HasPrefix(line, " ") || trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(lower, "reject this plan") &&
		strings.Contains(lower, "without providing feedback")
}

func normalInputPrompt(text, agent string) bool {
	normalized := strings.ToLower(agent)
	if !Supports(normalized) && !strings.Contains(normalized, "kimi") {
		return false
	}
	lines := cleanLines(text)
	if ompInputFramePrompt(lines, normalized) ||
		piInputFramePrompt(lines, normalized) ||
		agyInputFramePrompt(lines, normalized) ||
		openCodeInputPrompt(lines, normalized) ||
		kimiInputFramePrompt(lines, normalized) {
		return true
	}
	for index := len(lines) - 1; index >= 0 && index >= len(lines)-10; index-- {
		if !normalPromptPattern.MatchString(lines[index]) &&
			(!strings.Contains(normalized, "hermes") || !hermesPlaceholderPattern.MatchString(lines[index])) {
			continue
		}
		validTail := true
		for _, line := range lines[index+1:] {
			if line == "" || chromePattern.MatchString(line) || statusFooterPattern.MatchString(line) {
				continue
			}
			validTail = false
			break
		}
		if validTail {
			return true
		}
	}
	return false
}

// ompInputFramePrompt detects omp's idle composer: a bare input line between
// two full-width rules, with the context-usage status line at the bottom.
func ompInputFramePrompt(lines []string, agent string) bool {
	if !ompAskAgent(agent) {
		return false
	}
	return ruleFramedStatusPrompt(lines)
}

// agyInputFramePrompt detects Antigravity CLI's idle composer, as 1.5.24 draws it: an input line
// starting with ">" (empty, a placeholder such as "Auto mode: …", or text not sent yet) between
// two full-width rules, and under them only agy's "? for shortcuts" line, its mode line and its
// usage line. A dialog drawn over it ends the frame, so a question is never read as idle.
func agyInputFramePrompt(lines []string, agent string) bool {
	if !isAgyAgent(agent) {
		return false
	}
	last := len(lines) - 1
	for last >= 0 && lines[last] == "" {
		last--
	}
	index := last
	for index >= 0 && (lines[index] == "" || agyStatusLinePattern.MatchString(lines[index]) ||
		agyModeLinePattern.MatchString(lines[index]) || agyShortcutsLinePattern.MatchString(lines[index])) {
		index--
	}
	if index == last || index < 2 || !terminalRulePattern.MatchString(lines[index]) {
		return false
	}
	index--
	for index >= 0 && lines[index] == "" {
		index--
	}
	if index < 1 || !agyInputLinePattern.MatchString(lines[index]) {
		return false
	}
	index--
	return index >= 0 && terminalRulePattern.MatchString(lines[index])
}

var (
	// "? for shortcuts", with agy's mode and model often on the same line to its right.
	agyShortcutsLinePattern = regexp.MustCompile(`^\? for shortcuts\b`)
	agyInputLinePattern     = regexp.MustCompile(`^>(?:\s|$)`)
)

func piInputFramePrompt(lines []string, agent string) bool {
	agent = strings.ToLower(strings.TrimSpace(agent))
	if agent != "pi" && !strings.HasPrefix(agent, "pi-") {
		return false
	}
	return ruleFramedStatusPrompt(lines)
}

func ruleFramedStatusPrompt(lines []string) bool {
	last := len(lines) - 1
	for last >= 0 && lines[last] == "" {
		last--
	}
	if last < 1 || !contextUsageStatusPattern.MatchString(lines[last]) {
		return false
	}
	rules := 0
	for index := last - 1; index >= 0 && index >= last-6; index-- {
		if !terminalRulePattern.MatchString(lines[index]) {
			continue
		}
		rules++
		if rules == 2 {
			return true
		}
	}
	return false
}

func openCodeInputPrompt(lines []string, agent string) bool {
	if !strings.Contains(strings.ToLower(agent), "opencode") {
		return false
	}
	for index := len(lines) - 1; index >= 0 && index >= len(lines)-12; index-- {
		if openCodeInputPromptPattern.MatchString(lines[index]) {
			return true
		}
	}
	return false
}

func kimiInputFramePrompt(lines []string, agent string) bool {
	if !strings.Contains(strings.ToLower(agent), "kimi") {
		return false
	}
	for footer := len(lines) - 1; footer >= 2 && footer >= len(lines)-12; footer-- {
		if !ompInputFooterPattern.MatchString(lines[footer]) {
			continue
		}
		prompt := footer - 1
		for prompt >= 0 && lines[prompt] == "" {
			prompt--
		}
		if prompt < 1 || !normalPromptPattern.MatchString(lines[prompt]) {
			continue
		}
		header := prompt - 1
		for header >= 0 && lines[header] == "" {
			header--
		}
		if header >= 0 && ompInputHeaderPattern.MatchString(lines[header]) {
			return true
		}
	}
	return false
}

// agyMenuFocusPattern matches Antigravity's focused menu row ("> 1. Yes"). It
// marks focus with a plain ">" where every other agent uses "❯" or "›".
var agyMenuFocusPattern = regexp.MustCompile(`(?m)^(\s*)> (\d+\.\s)`)

// agyRequestedCommand is what Antigravity names under "Requesting permission
// for:", up to the question: the command itself. Without it the command was
// taken from the last line above the menu's end that looked like one, which on
// 1.5.22 is the key-hint row, and on older screens the user's own message.
func agyRequestedCommand(lines []string) string {
	start := -1
	for index, line := range lines {
		if strings.EqualFold(strings.TrimSpace(line), "requesting permission for:") {
			start = index + 1
		}
	}
	if start < 0 {
		return ""
	}
	// agy cuts the command six columns short of the pane, mid-word; its rule above
	// the dialog spans the pane. A line cut at exactly that width continues on the
	// next without a space; any shorter line was broken at a space.
	cut := 0
	for index := start - 2; index >= 0; index-- {
		if rule := strings.TrimSpace(lines[index]); rule != "" && strings.Trim(rule, "─") == "" {
			cut = utf8.RuneCountInString(rule) - agyCommandMargin
			break
		}
	}
	var command strings.Builder
	previous := ""
	for _, line := range lines[start:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasSuffix(trimmed, "?") || menuPattern.MatchString(line) {
			break
		}
		if command.Len() > 0 && !(cut > 0 && utf8.RuneCountInString(previous) == cut) {
			command.WriteByte(' ')
		}
		command.WriteString(trimmed)
		previous = line
	}
	return command.String()
}

// agyCommandMargin is how many columns short of the pane agy cuts the command it
// asks about (measured on 1.5.22 at 45, 52 and 60 columns).
const agyCommandMargin = 6

// agyJoinWrappedChoices puts back together the choices agy wraps in a narrow pane
// (a phone's width): agy breaks a long choice at a space or after a hyphen and
// starts the rest at the left edge, where a menu parser would see the menu end.
func agyJoinWrappedChoices(text string) string {
	lines := strings.Split(text, "\n")
	joined := make([]string, 0, len(lines))
	// Only a dialog's menu: its first choice comes right under its question.
	inMenu := false
	asked := false
	for _, line := range lines {
		bare := strings.TrimRight(line, " \r")
		switch {
		case menuPattern.MatchString(bare):
			if match := menuPattern.FindStringSubmatch(bare); match[2] == "1" {
				inMenu = asked
			}
		case inMenu && bare != "" && !strings.HasPrefix(bare, " ") &&
			!approvalContinuation(bare) && !agyStatusLinePattern.MatchString(bare):
			previous := strings.TrimRight(joined[len(joined)-1], " \r")
			if !strings.HasSuffix(previous, "-") {
				previous += " "
			}
			joined[len(joined)-1] = previous + bare
			continue
		default:
			inMenu = false
		}
		joined = append(joined, line)
		if bare != "" {
			asked = strings.HasSuffix(strings.TrimSpace(bare), "?")
		}
	}
	return strings.Join(joined, "\n")
}

func isAgyAgent(agent string) bool {
	agent = strings.ToLower(strings.TrimSpace(agent))
	return agent == "agy" || strings.Contains(agent, "antigravity")
}

// agyStatusLinePattern matches the usage line Antigravity keeps under its
// dialogs; it is chrome, not output newer than the menu. Up to 1.4.7 it is a bar,
// "Context [░░░] 11.1k/1M (1%)"; 1.5.22 writes "context 45% of 1M · 5h 64% resets …".
var agyStatusLinePattern = regexp.MustCompile(`^\s*(?:Context \[|context \d+% of \S+ ·)`)

// Claude Code asks whether to trust a folder the first time it runs there, before anything
// else: "Is this a project you created or one you trust?", with "No, exit" and "Yes, I trust
// this folder", unnumbered and the refusal first. A session started from a phone stops there,
// so it is offered as an approval, answered like any other by moving the pointer. Only when it
// is the last thing on screen: a copy above newer output is history, not a question.
//
// Antigravity CLI asks the same in a new folder: "Do you trust the contents of this project?",
// with "Yes, I trust this folder" first and "No, exit", its pointer a ">", its footer
// "↑/↓ Navigate · enter Confirm", and under that only its own mode and usage lines.
var (
	claudeTrustQuestion = regexp.MustCompile(`(?i)\b(?:one you trust|trust the files in this folder|do you trust)\b`)
	claudeTrustRow      = regexp.MustCompile(`^((?:❯|>)\s*)?(?:\d+\.\s+)?((?:Yes|No)\b.*)$`)
	claudeTrustFooter   = regexp.MustCompile(`(?i)enter to confirm|esc to (?:cancel|exit)|navigate · enter confirm`)
	agyTrustFooter      = regexp.MustCompile(`(?i)navigate · enter confirm$`)
	// agy's mode line under its dialogs: mode, model and effort, as "auto · Gemini 4 Neon · high".
	agyModeLinePattern = regexp.MustCompile(`^\S+ · [^·]+ · \S+$`)
)

func claudeTrustDetails(lines []string) ([]string, int, string) {
	question := -1
	for index := len(lines) - 1; index >= 0; index-- {
		if claudeTrustQuestion.MatchString(lines[index]) {
			question = index
			break
		}
	}
	if question < 0 {
		return nil, 0, ""
	}
	var options []string
	focus, last := 0, -1
	trusts, exits := false, false
	for index := question + 1; index < len(lines) && index <= question+12; index++ {
		match := claudeTrustRow.FindStringSubmatch(lines[index])
		if match == nil {
			if len(options) > 0 && lines[index] != "" {
				break
			}
			continue
		}
		label := compact(match[2], 200)
		lower := strings.ToLower(label)
		trusts = trusts || strings.Contains(lower, "trust") || strings.Contains(lower, "proceed")
		exits = exits || strings.Contains(lower, "exit")
		if match[1] != "" {
			focus = len(options)
		}
		options = append(options, label)
		last = index
	}
	if len(options) < 2 || !trusts || !exits {
		return nil, 0, ""
	}
	// Nothing after the choices but the dialog's own footer, and below agy's footer only agy's
	// own mode and usage lines.
	agyFooter := false
	for _, line := range lines[last+1:] {
		switch {
		case line == "":
		case agyTrustFooter.MatchString(line):
			agyFooter = true
		case claudeTrustFooter.MatchString(line):
		case agyFooter && (agyStatusLinePattern.MatchString(line) || agyModeLinePattern.MatchString(line)):
		default:
			return nil, 0, ""
		}
	}
	folder := ""
	for index := question - 1; index >= 0 && index >= question-6; index-- {
		if strings.HasPrefix(strings.ToLower(lines[index]), "accessing workspace") {
			for _, next := range lines[index+1 : question] {
				if next != "" {
					folder = next
					break
				}
			}
			break
		}
	}
	command := "Trust this folder?"
	if folder != "" {
		command = "Trust " + folder + "?"
	}
	return options, focus, command
}

// What Claude's trust question says, in its own words: from the question to the end of its
// paragraph. Nil when the trust question is not what is asked now.
func claudeTrustAsks(lines []string) []string {
	if options, _, _ := claudeTrustDetails(lines); len(options) == 0 {
		return nil
	}
	for index := len(lines) - 1; index >= 0; index-- {
		if !claudeTrustQuestion.MatchString(lines[index]) {
			continue
		}
		var asked []string
		for _, line := range lines[index:] {
			if line == "" {
				break
			}
			asked = append(asked, line)
		}
		return asked
	}
	return nil
}

// TrustQuestionOpen answers whether the screen is a folder-trust question, Claude Code's or
// Antigravity CLI's, asked now: the question a session started in a new folder stops on before
// it reads anything typed to it.
func TrustQuestionOpen(text, agent string) bool {
	normalized := strings.ToLower(agent)
	if !strings.Contains(normalized, "claude") && !isAgyAgent(normalized) {
		return false
	}
	options, _, _ := claudeTrustDetails(cleanLines(text))
	return len(options) > 0
}

// TrustsTheFolder answers whether a choice of the trust question trusts the folder, rather than
// refusing it ("No, exit").
func TrustsTheFolder(choice string) bool {
	lower := strings.ToLower(strings.TrimSpace(choice))
	return strings.HasPrefix(lower, "yes") && !strings.Contains(lower, "exit")
}

// PlainScreen is a pane's screen as plain text: no colours or cursor movement, one line per
// terminal line, blank lines at the ends dropped.
func PlainScreen(text string) string {
	return strings.Trim(strings.Join(cleanLines(text), "\n"), "\n")
}
