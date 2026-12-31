package viz

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"learninghub/internal/bidi"
)

const (
	minOptions  = 2
	maxOptions  = 5
	maxQuestion = 300
	maxCode     = 1200
	maxOption   = 160
	maxFeedback = 300
)

// Option is one choice of a Check. Feedback says why it is right or wrong.
type Option struct {
	Text     string
	Correct  bool
	Feedback string
}

// Check is a question in the middle of a lesson with exactly one correct option. Which one that is, and every
// feedback, must stay out of a page until it is answered.
type Check struct {
	Question string
	Code     string // "" = none
	Options  []Option
}

func (c *Check) QuestionDir() string { return Dir(c.Question) }
func (o Option) TextDir() string     { return Dir(o.Text) }
func (o Option) FeedbackDir() string { return Dir(o.Feedback) }

func parseCheck(spec []byte) (*Check, error) {
	var c Check
	if err := json.Unmarshal(spec, &c); err != nil {
		return nil, invalid("%v", err)
	}
	c.Question = clean(c.Question)
	if err := length("question", c.Question, 1, maxQuestion); err != nil {
		return nil, err
	}
	c.Code = cleanCode(c.Code)
	if err := length("code", c.Code, 0, maxCode); err != nil {
		return nil, err
	}
	if n := len(c.Options); n < minOptions || n > maxOptions {
		return nil, invalid("%d options, want %d to %d", n, minOptions, maxOptions)
	}
	correct, seen := 0, map[string]bool{}
	for i := range c.Options {
		o := &c.Options[i]
		o.Text, o.Feedback = clean(o.Text), clean(o.Feedback)
		if err := length(fmt.Sprintf("option %d", i+1), o.Text, 1, maxOption); err != nil {
			return nil, err
		}
		if err := length(fmt.Sprintf("feedback of option %d", i+1), o.Feedback, 1, maxFeedback); err != nil {
			return nil, err
		}
		if seen[o.Text] {
			return nil, invalid("option %d is there twice", i+1)
		}
		seen[o.Text] = true
		if o.Correct {
			correct++
		}
	}
	if correct != 1 {
		return nil, invalid("%d correct options, want 1", correct)
	}
	return &c, nil
}

// plain is the question and its options without the answer: this text is searched and sent to the AI.
func (c *Check) plain() string {
	var o []string
	for _, x := range c.Options {
		o = append(o, x.Text)
	}
	return c.Question + " (" + strings.Join(o, " | ") + ")"
}

// cleanCode is codeText without blank lines at the start.
func cleanCode(s string) string { return strings.TrimLeft(codeText(s), "\n") }

// codeText is clean for code: it keeps lines and indentation.
func codeText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, bidi.Strip(s))
	return strings.TrimRight(s, " \t\n")
}
