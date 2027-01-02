package commands

import (
	"os"
	"strings"
	"testing"
)

// An agent reads these texts and not the code. A text that forgets the cost
// makes it use up the report limit of somebody for a question that one
// statistics call answers.
func TestAgentTextsNameTheCostOfAReport(t *testing.T) {
	for path, rules := range map[string][]string{
		"../../skills/investviews/SKILL.md": {
			"one use of the report limit",
			"A question about a price, a trend or a comparison goes to `stats`",
			"get a yes before the call",
			"`investviews report list` first",
			"Never call `report create` in a loop",
			"`reports_not_in_plan`, `report_limit_reached` or `read_only_token`",
		},
		"../mcpserver/instructions.md": {
			"one use of the report limit",
			"question about a price, a trend or a comparison needs no report",
		},
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(raw)), " ")
		for _, rule := range rules {
			if !strings.Contains(text, rule) {
				t.Errorf("%s does not say %q", path, rule)
			}
		}
		for _, old := range []string{"no report command", "does not produce reports", "does **not** produce reports", "stay pending"} {
			if strings.Contains(text, old) {
				t.Errorf("%s still says %q: the API makes reports", path, old)
			}
		}
	}
}
