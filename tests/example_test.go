package tests

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// exampleDir is the example for people who try the agent. docs and README.md name its four problems.
const exampleDir = "../example"

// wantProblems are the problems that the agent has to find, see TestExample_HasFourProblems.
var wantProblems = []string{
	"hotel: 2026-11-10 Ben Okafor 214.00",
	"meals: 2026-11-12 Carla Mendes 73.40",
	"receipt: 2026-11-19 David Lindqvist 38.90",
	"taxi: 2026-11-24 Emma Rossi 67.50",
}

func TestExample_Works(t *testing.T) {
	m := newMockModel(t, textReply("done"))
	// The paths in the settings are those in the container.
	data, err := os.ReadFile(filepath.Join(exampleDir, "config", "agent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	settings := string(data)
	for old, value := range map[string]string{
		`base_url = "http://host.containers.internal:8000/v1"`: fmt.Sprintf("base_url = %q", m.url),
		`"/config/skills"`: strconv.Quote(realPath(t, filepath.Join(exampleDir, "config", "skills"))),
		`"/work"`:          strconv.Quote(realPath(t, filepath.Join(exampleDir, "work"))),
	} {
		if strings.Count(settings, old) != 1 {
			t.Fatalf("agent.toml has %s %d times, want once", old, strings.Count(settings, old))
		}
		settings = strings.Replace(settings, old, value, 1)
	}

	got := runAgent(t, "--config", writeConfig(t, settings), "question")
	wantAnswer(t, got, "done\n")
	if lines := warnings(t, got); len(lines) != 0 {
		t.Errorf("warnings: %q", lines)
	}
	if prompt := fmt.Sprint(m.request(t, 0).messages(t)[0]["content"]); !strings.Contains(prompt, "expense-check") {
		t.Errorf("the system prompt has no skill: %q", prompt)
	}
	names := toolNames(t, m.request(t, 0))
	slices.Sort(names)
	if want := []string{"exec", "read_file", "write_file"}; !slices.Equal(names, want) {
		t.Errorf("tools = %q, want %q", names, want)
	}
}

// approved matches the note for an expensive taxi. The name is required.
var approved = regexp.MustCompile(`^approved by \S`)

// The rules are the same as in the skill's references/limits.md.
func TestExample_HasFourProblems(t *testing.T) {
	file, err := os.Open(filepath.Join(exampleDir, "work", "expenses.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if header := strings.Join(rows[0], ","); header != "date,employee,category,amount_eur,receipt,note" {
		t.Fatalf("header = %q", header)
	}
	rows = rows[1:]
	if len(rows) != 60 {
		t.Errorf("%d expenses, want 60", len(rows))
	}

	var problems []string
	add := func(rule, day string, cents int) {
		problems = append(problems, fmt.Sprintf("%s: %s %d.%02d", rule, day, cents/100, cents%100))
	}
	meals := map[string]int{}
	for _, row := range rows {
		day, category, note := row[0]+" "+row[1], row[2], row[5]
		euros, rest, _ := strings.Cut(row[3], ".")
		cents, err := strconv.Atoi(euros + rest)
		if err != nil || len(rest) != 2 {
			t.Fatalf("amount %q, want a number with two decimal places", row[3])
		}
		switch category {
		case "meals":
			meals[day] += cents
			if cents > 60_00 {
				t.Errorf("%s: one meal is over the limit, so nobody has to add anything up", day)
			}
		case "hotel":
			if cents > 180_00 {
				add("hotel", day, cents)
			}
		case "taxi":
			if cents > 50_00 && !approved.MatchString(note) {
				add("taxi", day, cents)
			}
		case "train", "supplies":
		default:
			t.Errorf("unknown category %q", category)
		}
		if cents > 25_00 && row[4] != "yes" {
			add("receipt", day, cents)
		}
	}
	for day, cents := range meals {
		if cents > 60_00 {
			add("meals", day, cents)
		}
	}
	slices.Sort(problems)
	if !slices.Equal(problems, wantProblems) {
		t.Errorf("problems = %q, want %q", problems, wantProblems)
	}
}
