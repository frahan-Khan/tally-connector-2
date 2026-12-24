package journal

import "testing"

func TestJournalSurvivesRestartAndNeverRepeats(t *testing.T) {
	dir := t.TempDir()
	j, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, fresh, _ := j.Begin("r1", 9000, "g"); !fresh {
		t.Fatal("first Begin must be fresh")
	}
	if _, fresh, _ := j.Begin("r1", 9000, "g"); fresh {
		t.Fatal("second Begin must not be fresh")
	}
	j.Finish("r1", "<RESPONSE/>")
	j.Begin("r2", 9000, "g") // left posting: outcome unknown
	j.Begin("r3", 9000, "g")
	j.Abort("r3")
	since := j.Since
	j.Close()

	j2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j2.Close()
	if e, _ := j2.Get("r1"); e.State != Done || e.Body != "<RESPONSE/>" {
		t.Errorf("r1 after restart: %+v", e)
	}
	if e, _ := j2.Get("r2"); e.State != Posting {
		t.Errorf("r2 after restart: %+v", e)
	}
	if e, _ := j2.Get("r3"); e.State != NotSent {
		t.Errorf("r3 after restart: %+v", e)
	}
	if !j2.Since.Equal(since) {
		t.Errorf("since changed: %v vs %v", j2.Since, since)
	}
	if _, fresh, _ := j2.Begin("r1", 9000, "g"); fresh {
		t.Error("r1 must never be posted again after restart")
	}
}
