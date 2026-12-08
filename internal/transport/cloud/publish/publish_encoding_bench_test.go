package publish

import (
	"encoding/json"
	"testing"
)

func BenchmarkPublisherEncoding(b *testing.B) {
	var root struct {
		Sessions []map[string]any `json:"sessions"`
	}
	body := scanOf(0, []workingRow{{id: "%10", state: "working", verb: "Thinking", activity: 100, tokens: 50, agents: 2}})
	if err := json.Unmarshal(body, &root); err != nil {
		b.Fatal(err)
	}
	row := root.Sessions[0]
	for _, name := range []string{"wire_body", "identity", "steady", "parse_list"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				switch name {
				case "wire_body":
					_ = mustJSON(map[string]any{"session": row, "at": json.RawMessage(`1000`), "scan": json.RawMessage(`{"complete":true}`)})
				case "identity":
					_ = mustJSON(withoutFreshness(row))
				case "steady":
					_ = mustJSON(volatileFree(withoutFreshness(row)))
				case "parse_list":
					var value map[string]any
					if err := json.Unmarshal(body, &value); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
