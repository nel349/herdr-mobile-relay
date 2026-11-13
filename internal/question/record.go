package question

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Asked is a question call as the agent's own record holds it: Claude Code's
// AskUserQuestion tool input, with every question, label, description and
// preview exactly as written. The screen draws the same call, but with
// previews it shows no descriptions and runs each preview into the labels, so
// what a question says comes from here and only where it stands comes from the
// screen.
type Asked struct {
	ToolUseID string
	Questions []AskedQuestion
}

type AskedQuestion struct {
	Question    string        `json:"question"`
	Header      string        `json:"header"`
	MultiSelect bool          `json:"multiSelect"`
	Options     []AskedOption `json:"options"`
}

type AskedOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	Preview     string `json:"preview"`
}

// Record answers the call still open in an agent's record, or nil. It is
// called only when the screen may show a question, since it reads the record.
type Record func() *Asked

// AskTool is the name Claude Code asks with.
const AskTool = "AskUserQuestion"

// ParseAsked reads an AskUserQuestion input. A call it cannot read whole is
// nil, and the screen alone is used.
func ParseAsked(toolUseID, input string) *Asked {
	var fields struct {
		Questions []AskedQuestion `json:"questions"`
	}
	if json.Unmarshal([]byte(input), &fields) != nil || len(fields.Questions) == 0 {
		return nil
	}
	for _, asked := range fields.Questions {
		if strings.TrimSpace(asked.Question) == "" || len(asked.Options) == 0 {
			return nil
		}
	}
	return &Asked{ToolUseID: toolUseID, Questions: fields.Questions}
}

// fromRecord builds Claude's question from its record and the screen: the
// record gives the words, the screen which question shows, where the pointer
// is, what is ticked, and whether the own-answer and chat rows are drawn. It
// is nil when the screen shows none of the record's questions, as on the
// final review, which the screen parser reads on its own.
func fromRecord(text string, asked *Asked) *Interaction {
	if asked == nil {
		return nil
	}
	lines := cleanLines(text)
	current, questionLine := -1, -1
	for index, line := range lines {
		for place, candidate := range asked.Questions {
			if line == strings.TrimSpace(candidate.Question) {
				current, questionLine = place, index
			}
		}
	}
	if current < 0 {
		return nil
	}
	record := asked.Questions[current]
	many := record.MultiSelect

	// The numbered rows under the question: the options, then the own-answer
	// row when it is drawn, then "Chat about this", numbered in some layouts.
	type row struct {
		number int
		focus  bool
		ticked bool
		text   string
	}
	var rows []row
	expected := 1
	submitFocus, chatFocus, canChat := false, false, false
	for _, line := range lines[questionLine+1:] {
		if match := chatPattern.FindStringSubmatch(line); match != nil {
			canChat, chatFocus = true, match[1] != ""
			continue
		}
		if match := submitPattern.FindStringSubmatch(line); match != nil {
			submitFocus = match[1] != ""
			continue
		}
		if match := checkboxPattern.FindStringSubmatch(line); match != nil {
			number, _ := strconv.Atoi(match[2])
			if number == expected {
				rows = append(rows, row{number: number, focus: match[1] != "", ticked: strings.TrimSpace(match[3]) != "", text: firstColumn(match[4])})
				expected++
			}
			continue
		}
		if match := menuPattern.FindStringSubmatch(line); match != nil {
			number, _ := strconv.Atoi(match[2])
			if number == expected {
				label := firstColumn(match[3])
				rows = append(rows, row{number: number, focus: match[1] != "", ticked: selectedPattern.MatchString(label), text: strings.TrimSpace(selectedPattern.ReplaceAllString(label, ""))})
				expected++
			}
		}
	}
	if len(rows) < len(record.Options) {
		return nil
	}

	options := make([]Option, len(record.Options))
	focus := Focus{Kind: "option"}
	for index, option := range record.Options {
		options[index] = Option{
			Index:       index,
			Label:       option.Label,
			Description: option.Description,
			Preview:     option.Preview,
			Selected:    rows[index].ticked,
		}
		if rows[index].focus {
			focus = Focus{Kind: "option", Index: index}
		}
	}
	other := Other{Hidden: true}
	allOptions := len(options)
	// "Chat about this" and Submit were taken out above, so a row after the
	// options is the own-answer row; with previews Claude Code draws none.
	if len(rows) > len(options) {
		own := rows[len(options)]
		other = Other{Selected: own.ticked}
		if !otherPattern.MatchString(own.text) {
			other.Text = own.text
		}
		if own.focus {
			focus = Focus{Kind: "option", Index: len(options)}
		}
		allOptions++
	}
	if submitFocus && many {
		focus = Focus{Kind: "submit"}
	}
	if chatFocus {
		focus = Focus{Kind: "chat"}
	}
	// Steps are counted as the relay counts them for every agent: each
	// question, then the review Claude Code draws as its own last tab.
	position, total := 0, 0
	if len(asked.Questions) > 1 {
		position, total = current+1, len(asked.Questions)
		if _, onScreen := claudePosition(text); onScreen > total {
			total = onScreen
		}
	}
	submit := "Submit"
	if position > 0 && position < total {
		submit = "Next"
	}
	kind := "single_select"
	if many {
		kind = "multi_select"
	}
	interaction := &Interaction{
		Kind:           kind,
		Question:       record.Question,
		Options:        options,
		Other:          other,
		SubmitLabel:    submit,
		CanChat:        canChat,
		CanGoBack:      current > 0,
		QuestionIndex:  position,
		QuestionTotal:  total,
		Focus:          focus,
		AllOptionCount: allOptions,
		Agent:          "claude",
	}
	interaction.ID = interactionID(interaction)
	return interaction
}

// firstColumn is a row's own text without what is drawn beside it, such as a
// preview's box, which starts after a wide gap.
func firstColumn(text string) string {
	if cut := columnGapPattern.FindStringIndex(text); cut != nil && cut[0] > 0 {
		text = text[:cut[0]]
	}
	return strings.TrimSpace(text)
}
