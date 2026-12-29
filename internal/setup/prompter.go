package setup

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

var (
	errInputEnded = errors.New("the input ended before the last answer")
	errAskAgain   = errors.New("ask again") // makes ask repeat its question without a message
)

// Prompter asks questions on Out, one line of In per answer.
type Prompter struct {
	In  *bufio.Reader // it reads ahead, so all that ask on the same input have to share it
	Out io.Writer
	Yes bool // take the defaults without asking
}

// ask passes the answer, or def for an empty one, to use, and asks again as
// long as that returns an error. With Yes, it takes def.
func (p Prompter) ask(question, def string, use func(string) error) error {
	if p.Yes {
		return use(def)
	}
	for {
		answer, err := p.prompt(question, def)
		if err != nil {
			return err
		}
		if answer == "" {
			answer = def
		}
		if err := use(answer); err == nil {
			return nil
		} else if !errors.Is(err, errAskAgain) {
			p.notef("%v", err)
		}
	}
}

// choose asks for one of names, by number or name, with a menu that has a line for
// each. It returns -1 for Enter, which stands for enter; if that's empty, there's no default.
func (p Prompter) choose(title string, lines, names []string, enter string) (int, error) {
	p.menu(title, lines)
	chosen := -1
	err := p.ask(orEnter("Number or name", enter), "", func(answer string) (err error) {
		if answer == "" && enter != "" {
			return nil
		}
		if answer == "" {
			return errors.New("this has no default; choose one from the list")
		}
		chosen, err = pick(names, answer)
		return err
	})
	return chosen, err
}

// orEnter adds to a question what Enter stands for, if it stands for anything.
func orEnter(question, enter string) string {
	if enter == "" {
		return question
	}
	return question + ", or Enter for " + enter
}

// confirm asks a yes-or-no question. def is the answer that Enter gives.
func (p Prompter) confirm(question string, def bool) (bool, error) {
	hint := "y/N"
	if def {
		hint = "Y/n"
	}
	for {
		answer, err := p.prompt(question, hint)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "":
			return def, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		p.notef("answer y or n")
	}
}

// prompt shows a question, with hint in brackets if there's one, and reads the answer.
func (p Prompter) prompt(question, hint string) (string, error) {
	if hint != "" {
		question += " [" + hint + "]"
	}
	p.printf("%s: ", question)
	line, err := p.In.ReadString('\n')
	line = strings.TrimSpace(line)
	// The last line may lack its newline.
	if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
		p.printf("\n")
		if errors.Is(err, io.EOF) {
			return "", errInputEnded
		}
		return "", err
	}
	return line, nil
}

func (p Prompter) menu(title string, lines []string) {
	p.printf("\n%s:\n", title)
	width := len(strconv.Itoa(len(lines)))
	for i, line := range lines {
		p.printf("  %*d) %s\n", width, i+1, line)
	}
}

func (p Prompter) notef(format string, a ...any) {
	p.printf("%s", indent(fmt.Sprintf(format, a...)+"\n"))
}

func (p Prompter) printf(format string, a ...any) { fmt.Fprintf(p.Out, format, a...) }

// pick finds answer in names, or else as a number counted from 1.
func pick(names []string, answer string) (int, error) {
	if i := slices.Index(names, answer); i >= 0 {
		return i, nil
	}
	i, err := strconv.Atoi(answer)
	if err != nil {
		return 0, fmt.Errorf("%q isn't in the list", answer)
	}
	if i < 1 || i > len(names) {
		return 0, fmt.Errorf("there's no number %d in the list", i)
	}
	return i - 1, nil
}

func indent(text string) string {
	lines := strings.SplitAfter(text, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			lines[i] = "  " + line
		}
	}
	return strings.Join(lines, "")
}
