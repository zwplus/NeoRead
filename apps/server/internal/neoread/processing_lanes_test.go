package neoread

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Exercise the same interpreter and argument layout as the bundled processor.
func fakeProcessor(t *testing.T, variable, source string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "fixture.mjs")
	if err = os.WriteFile(script, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEOREAD_NODE", node)
	t.Setenv(variable, script)
}

// A batch import parses two papers at once on ordinary machines, one on small ones.
func TestPaperParsingRunsTwoDocumentsConcurrently(t *testing.T) {
	if lanes := processingLanes(8 << 30); len(lanes) != 2 {
		t.Fatalf("8 GB machine lanes: %v", lanes)
	}
	dir := t.TempDir()
	running, overlap := filepath.Join(dir, "running"), filepath.Join(dir, "overlap")
	if err := os.Mkdir(running, 0700); err != nil {
		t.Fatal(err)
	}
	// Each parse waits up to 3 s for a peer; serial workers never see one.
	fakeProcessor(t, "NEOREAD_PROCESSOR", `
import fs from "node:fs";
import {setTimeout as sleep} from "node:timers/promises";
const dir=process.env.FAKE_RUNNING, marker=dir+"/"+process.pid;
fs.writeFileSync(marker,"");
for(let i=0;i<30;i++){
  if(fs.readdirSync(dir).length>=2){
    fs.appendFileSync(process.env.FAKE_OVERLAP,process.pid+"\n");
    break;
  }
  await sleep(100);
}
await sleep(300);
fs.unlinkSync(marker);
process.exit(1);
`)
	t.Setenv("FAKE_RUNNING", running)
	t.Setenv("FAKE_OVERLAP", overlap)
	s := testServer(t)
	s.Token = "test-secret"
	docs := []Document{paperDoc(t, s, testPDF(2)), paperDoc(t, s, testPDF(3))}
	ctx, cancel := context.WithCancel(context.Background())
	stop := s.StartProcessing(ctx)
	defer stop()
	defer cancel()
	deadline := time.Now().Add(20 * time.Second)
	for {
		done := 0
		for _, d := range docs {
			if p, err := s.Store.processing(d.ID); err == nil && p.Status == "failed" {
				done++
			}
		}
		if done == len(docs) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("parses did not finish")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if raw, _ := os.ReadFile(overlap); len(raw) == 0 {
		t.Fatal("papers parsed one at a time")
	}
}
