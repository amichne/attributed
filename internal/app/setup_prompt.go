package app

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// setupPrompter asks setup's questions. Both implementations write to the
// error stream, so stdout carries only the install result.
type setupPrompter interface {
	// chooseMany returns the selection the user accepts.
	chooseMany(title string, labels []string, selected []bool) ([]bool, error)
	// chooseOne returns the index the user picks, starting at current.
	chooseOne(title string, labels []string, current int) (int, error)
	// confirm returns the answer to a yes or no question.
	confirm(question string, affirmative bool) (bool, error)
	// note prints one line of information.
	note(text string)
}

// selectedLabels joins the selected labels for a one-line summary.
func selectedLabels(labels []string, selected []bool) string {
	var names []string
	for i, label := range labels {
		if selected[i] {
			names = append(names, label)
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// Terminal control sequences used by the key selector.
const (
	ansiHideCursor = "\x1b[?25l"
	ansiShowCursor = "\x1b[?25h"
	ansiClearBelow = "\x1b[J"
)

// keyPrompt is a small selector for a raw-mode terminal: arrow keys or j
// and k move, space toggles, and Enter accepts. It redraws in place and
// collapses each finished question to one summary line.
type keyPrompt struct {
	in  *bufio.Reader
	out io.Writer
	// drawn counts the lines of the current question on screen.
	drawn int
}

type keyKind int

const (
	keyOther keyKind = iota
	keyUp
	keyDown
	keyToggle
	keyEnter
	keyCancel
)

type keyPress struct {
	kind keyKind
	char byte
}

// readKey decodes one key from raw terminal input. End of input, Ctrl-C,
// Ctrl-D, and q cancel.
func readKey(in *bufio.Reader) (keyPress, error) {
	b, err := in.ReadByte()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return keyPress{kind: keyCancel}, nil
		}
		return keyPress{}, fmt.Errorf("read key: %w", err)
	}
	switch b {
	case 3, 4, 'q':
		return keyPress{kind: keyCancel}, nil
	case '\r', '\n':
		return keyPress{kind: keyEnter}, nil
	case ' ', 'x':
		return keyPress{kind: keyToggle}, nil
	case 'k':
		return keyPress{kind: keyUp}, nil
	case 'j':
		return keyPress{kind: keyDown}, nil
	case 0x1b:
		return readEscape(in)
	}
	return keyPress{kind: keyOther, char: b}, nil
}

// readEscape decodes the arrow-key sequences ESC [ A and ESC [ B, and
// their ESC O forms; other sequences are ignored.
func readEscape(in *bufio.Reader) (keyPress, error) {
	introducer, err := in.ReadByte()
	if err != nil || (introducer != '[' && introducer != 'O') {
		return keyPress{kind: keyOther}, nil
	}
	final, err := in.ReadByte()
	if err != nil {
		return keyPress{kind: keyOther}, nil
	}
	switch final {
	case 'A':
		return keyPress{kind: keyUp}, nil
	case 'B':
		return keyPress{kind: keyDown}, nil
	}
	return keyPress{kind: keyOther}, nil
}

// draw replaces the lines of the current question with lines.
func (prompt *keyPrompt) draw(lines []string) {
	prompt.clear()
	for _, line := range lines {
		fmt.Fprintln(prompt.out, line)
	}
	prompt.drawn = len(lines)
}

// clear erases the lines of the current question.
func (prompt *keyPrompt) clear() {
	if prompt.drawn > 0 {
		fmt.Fprintf(prompt.out, "\x1b[%dA\r%s", prompt.drawn, ansiClearBelow)
	}
	prompt.drawn = 0
}

func (prompt *keyPrompt) chooseMany(title string, labels []string, selected []bool) ([]bool, error) {
	selected = slices.Clone(selected)
	help := "up/down move, space toggle, a all, n none, enter accept, q cancel"
	return selected, prompt.choose(title, labels, 0, help, func(lines []string, cursor int) []string {
		for i, label := range labels {
			mark := " "
			if selected[i] {
				mark = "x"
			}
			lines = append(lines, fmt.Sprintf("%s [%s] %s", pointer(i == cursor), mark, label))
		}
		return lines
	}, func(key keyPress, cursor int) {
		switch {
		case key.kind == keyToggle:
			selected[cursor] = !selected[cursor]
		case key.char == 'a':
			for i := range selected {
				selected[i] = true
			}
		case key.char == 'n':
			for i := range selected {
				selected[i] = false
			}
		}
	}, func() string {
		return selectedLabels(labels, selected)
	})
}

func (prompt *keyPrompt) chooseOne(title string, labels []string, current int) (int, error) {
	picked := current
	err := prompt.choose(title, labels, current, "up/down move, enter accept, q cancel", func(lines []string, cursor int) []string {
		picked = cursor
		for i, label := range labels {
			lines = append(lines, fmt.Sprintf("%s %s", pointer(i == cursor), label))
		}
		return lines
	}, func(keyPress, int) {}, func() string {
		return labels[picked]
	})
	return picked, err
}

// choose runs one selector question. render appends the option lines for
// the cursor, handle applies a key that is not movement, Enter, or cancel,
// and summary names the accepted answer.
func (prompt *keyPrompt) choose(
	title string,
	labels []string,
	cursor int,
	help string,
	render func(lines []string, cursor int) []string,
	handle func(key keyPress, cursor int),
	summary func() string,
) error {
	fmt.Fprint(prompt.out, ansiHideCursor)
	defer fmt.Fprint(prompt.out, ansiShowCursor)
	for {
		prompt.draw(append(render([]string{title}, cursor), "  "+help))
		key, err := readKey(prompt.in)
		if err != nil {
			prompt.clear()
			return err
		}
		switch key.kind {
		case keyCancel:
			prompt.clear()
			return errSetupCanceled
		case keyEnter:
			prompt.clear()
			fmt.Fprintf(prompt.out, "%s: %s\n", title, summary())
			return nil
		case keyUp:
			cursor = (cursor + len(labels) - 1) % len(labels)
		case keyDown:
			cursor = (cursor + 1) % len(labels)
		default:
			handle(key, cursor)
		}
	}
}

func pointer(active bool) string {
	if active {
		return ">"
	}
	return " "
}

func (prompt *keyPrompt) confirm(question string, affirmative bool) (bool, error) {
	hint := "[y/N]"
	if affirmative {
		hint = "[Y/n]"
	}
	fmt.Fprintf(prompt.out, "%s %s ", question, hint)
	for {
		key, err := readKey(prompt.in)
		if err != nil {
			fmt.Fprintln(prompt.out)
			return false, err
		}
		answer, known := affirmative, true
		switch {
		case key.kind == keyCancel:
			fmt.Fprintln(prompt.out)
			return false, errSetupCanceled
		case key.kind == keyEnter:
		case key.char == 'y' || key.char == 'Y':
			answer = true
		case key.char == 'n' || key.char == 'N':
			answer = false
		default:
			known = false
		}
		if known {
			fmt.Fprintln(prompt.out, yesNo(answer))
			return answer, nil
		}
	}
}

func yesNo(answer bool) string {
	if answer {
		return "yes"
	}
	return "no"
}

func (prompt *keyPrompt) note(text string) {
	fmt.Fprintln(prompt.out, text)
}

// linePrompt asks one line at a time. Setup uses it when the terminal
// cannot switch to raw input; it needs no cursor movement.
type linePrompt struct {
	in  *bufio.Reader
	out io.Writer
}

func (prompt *linePrompt) chooseMany(title string, labels []string, selected []bool) ([]bool, error) {
	selected = slices.Clone(selected)
	fmt.Fprintln(prompt.out, title)
	for {
		for i, label := range labels {
			mark := " "
			if selected[i] {
				mark = "x"
			}
			fmt.Fprintf(prompt.out, "  %d [%s] %s\n", i+1, mark, label)
		}
		line, err := prompt.readLine("Type numbers to toggle, a for all, n for none, Enter to accept: ")
		if err != nil {
			return nil, err
		}
		switch line {
		case "":
			return selected, nil
		case "a", "all":
			for i := range selected {
				selected[i] = true
			}
		case "n", "none":
			for i := range selected {
				selected[i] = false
			}
		default:
			toggles, ok := parseToggles(line, len(labels))
			if !ok {
				fmt.Fprintf(prompt.out, "Type numbers from 1 to %d separated by spaces or commas.\n", len(labels))
				continue
			}
			for _, index := range toggles {
				selected[index] = !selected[index]
			}
		}
	}
}

// parseToggles reads 1-based option numbers separated by spaces or commas
// and returns their 0-based indexes.
func parseToggles(line string, count int) ([]int, bool) {
	fields := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' })
	var indexes []int
	for _, field := range fields {
		number, err := strconv.Atoi(field)
		if err != nil || number < 1 || number > count {
			return nil, false
		}
		indexes = append(indexes, number-1)
	}
	return indexes, len(indexes) > 0
}

func (prompt *linePrompt) chooseOne(title string, labels []string, current int) (int, error) {
	fmt.Fprintln(prompt.out, title)
	for i, label := range labels {
		fmt.Fprintf(prompt.out, "  %d %s\n", i+1, label)
	}
	for {
		line, err := prompt.readLine(fmt.Sprintf("Choose 1 to %d [%d]: ", len(labels), current+1))
		if err != nil {
			return 0, err
		}
		if line == "" {
			return current, nil
		}
		if number, err := strconv.Atoi(line); err == nil && number >= 1 && number <= len(labels) {
			return number - 1, nil
		}
		fmt.Fprintf(prompt.out, "Type a number from 1 to %d.\n", len(labels))
	}
}

func (prompt *linePrompt) confirm(question string, affirmative bool) (bool, error) {
	hint := "[y/N]"
	if affirmative {
		hint = "[Y/n]"
	}
	for {
		line, err := prompt.readLine(question + " " + hint + " ")
		if err != nil {
			return false, err
		}
		switch strings.ToLower(line) {
		case "":
			return affirmative, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		fmt.Fprintln(prompt.out, "Type y or n.")
	}
}

func (prompt *linePrompt) note(text string) {
	fmt.Fprintln(prompt.out, text)
}

// readLine prints label and returns the next trimmed input line. End of
// input before an answer cancels setup.
func (prompt *linePrompt) readLine(label string) (string, error) {
	fmt.Fprint(prompt.out, label)
	line, err := prompt.in.ReadString('\n')
	if errors.Is(err, io.EOF) && line == "" {
		fmt.Fprintln(prompt.out)
		return "", errSetupCanceled
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read answer: %w", err)
	}
	return strings.TrimSpace(line), nil
}
