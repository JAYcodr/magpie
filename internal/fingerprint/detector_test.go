package fingerprint

import (
	"flag"
	"math"
	"testing"
)

var data = flag.String("quality-data", "", "pinned detector directory")

func TestCoverage(t *testing.T) {
	if _, err := Load(t.TempDir()); err == nil {
		t.Fatal("missing bank accepted")
	}
	p := .96
	d := &Detector{Models: []string{"gpt-5.6-sol"}}
	r := Summary{"scored", "gpt-5.6-sol", "reference_calibrated", &p, 3}
	check := func(want string) {
		t.Helper()
		if got := d.Decide("gpt-5.6-sol", r); got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	}
	check("paused")
	d.Models = append(d.Models, Luna)
	check("passed")
	r.Prediction = Luna
	check("isolated")
	for _, v := range []float64{.949, 1.01, math.NaN()} {
		p = v
		check("paused")
	}
	p = .99
	r.Probability = nil
	check("paused")
	r.Probability = &p
	r.ProbabilityStatus = "unavailable"
	check("paused")
	r.ProbabilityStatus = "reference_calibrated"
	r.Valid = 2
	check("paused")
	r.Valid = 3
	for _, v := range []string{"partial", "not_model", "unscorable", "unknown"} {
		r.Decision = v
		check("paused")
	}
}

func TestHoldout(t *testing.T) {
	if *data == "" {
		t.Skip("supply -quality-data")
	}
	d, err := Load(*data)
	if err != nil {
		t.Fatal(err)
	}
	samples, err := Holdout(*data)
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range d.Models {
		if !d.Covers(model) {
			continue
		}
		for _, truth := range []string{model, Luna} {
			for _, group := range []string{"group-1", "group-2"} {
				v := samples[truth+"/"+group]
				if len(v) < 3 {
					t.Fatal(truth, group)
				}
				s, err := d.Analyze(v[:3])
				if err != nil {
					t.Fatal(err)
				}
				if s.Probability == nil || s.Prediction != truth || d.Decide(model, s) == "paused" || (d.Decide(model, s) == "passed") != (truth == model) {
					t.Fatal(model, truth, s)
				}
				t.Logf("%s %s %s %.6f %s", model, truth, group, *s.Probability, d.Decide(model, s))
			}
		}
	}
}

func TestFinalOnly(t *testing.T) {
	final := `{"status":"completed","output":[{"type":"reasoning","content":[{"type":"output_text","text":"ignore"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"A B"}]}]}`
	stream := "data: {\"type\":\"response.output_text.delta\",\"output_index\":2,\"delta\":\" B\"}\n\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":1,\"delta\":\"A\"}\n\n"
	if _, err := Text([]byte(stream)); err == nil {
		t.Fatal("truncated")
	}
	for _, raw := range []string{final, stream + `data: {"type":"response.completed","response":` + final + "}\n\n"} {
		if v, err := Text([]byte(raw)); err != nil || v != "A B" {
			t.Fatalf("unexpected %q %v", v, err)
		}
	}
}
