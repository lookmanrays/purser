package git

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/testvectors"
)

type brokerParityFixture struct {
	IntentProbes []struct {
		Name         string         `json:"name"`
		Intent       map[string]any `json:"intent"`
		OK           bool           `json:"ok"`
		IntentDigest string         `json:"intent_digest"`
		Error        string         `json:"error"`
	} `json:"intent_probes"`
	AttemptProbes []struct {
		Name    string `json:"name"`
		Attempt string `json:"attempt"`
		OK      bool   `json:"ok"`
		Error   string `json:"error"`
	} `json:"attempt_probes"`
	LifecycleImmutableEffect struct {
		Intent              map[string]any `json:"intent"`
		IntentDigest        string         `json:"intent_digest"`
		ProtectedReceiptRef string         `json:"protected_receipt_ref"`
	} `json:"lifecycle_immutable_effect"`
	ReadbackReports map[string]map[string]any `json:"readback_reports"`
	ReportSnapshots struct {
		Snapshots []struct {
			Name      string         `json:"name"`
			Report    map[string]any `json:"report"`
			Canonical string         `json:"canonical"`
		} `json:"snapshots"`
	} `json:"report_snapshots"`
}

func loadBrokerParity(t *testing.T) brokerParityFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "broker", "parity.json"))
	if err != nil {
		t.Fatalf("ReadFile parity.json: %v", err)
	}
	var out brokerParityFixture
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("Unmarshal parity.json: %v", err)
	}
	// Re-decode dynamic maps through codec.DecodeObject so JSON numbers become int64, never float64.
	doc, err := codec.DecodeObject(raw)
	if err != nil {
		t.Fatalf("codec.DecodeObject parity.json: %v", err)
	}
	rawProbes := doc["intent_probes"].([]any)
	for i, item := range rawProbes {
		out.IntentProbes[i].Intent = item.(map[string]any)["intent"].(map[string]any)
	}
	imm := doc["lifecycle_immutable_effect"].(map[string]any)
	out.LifecycleImmutableEffect.Intent = imm["intent"].(map[string]any)
	readback := doc["readback_reports"].(map[string]any)
	for k, v := range readback {
		out.ReadbackReports[k] = v.(map[string]any)
	}
	snaps := doc["report_snapshots"].(map[string]any)["snapshots"].([]any)
	for i, item := range snaps {
		out.ReportSnapshots.Snapshots[i].Report = item.(map[string]any)["report"].(map[string]any)
	}
	return out
}

func makeIntent(repoID, branch, algo, oldOID, targetOID string) map[string]any {
	return map[string]any{
		"repository": repoID,
		"commitment": "C-notify",
		"work":       "W2",
		"generation": int64(2),
		"assignment": "AS-B",
		"slot":       "publish",
		"effect":     "F-publish",
		"capability": "git.commit",
		"resource":   branch,
		"expected_old": map[string]any{
			"kind":      "git.commit",
			"algorithm": algo,
			"digest":    oldOID,
		},
		"target": map[string]any{
			"kind":      "git.commit",
			"algorithm": algo,
			"digest":    targetOID,
		},
		"purpose": "Publish the verified retry change on the allowed local branch.",
		"grant":   "G-publish",
	}
}

func cloneMap(m map[string]any) map[string]any {
	raw, err := codec.Encode(m)
	if err != nil {
		panic(err)
	}
	cp, err := codec.DecodeObject(raw)
	if err != nil {
		panic(err)
	}
	return cp
}

func mustIntentDigest(t *testing.T, intent map[string]any) string {
	t.Helper()
	d, err := codec.Hash(codec.TagEffect, intent)
	if err != nil {
		t.Fatalf("codec.Hash(TagEffect): %v", err)
	}
	return d
}

func admitAuth(t *testing.T, intent map[string]any, attempt string) AuthorizeFunc {
	t.Helper()
	wantDigest := mustIntentDigest(t, intent)
	return func(p Prepared) (map[string]any, bool, error) {
		if p.IntentDigest != wantDigest {
			t.Fatalf("Prepared.IntentDigest = %q, want %q", p.IntentDigest, wantDigest)
		}
		return map[string]any{
			"disposition": "admitted",
			"details": map[string]any{
				"effect":        intent["effect"],
				"attempt":       attempt,
				"intent_digest": p.IntentDigest,
				"state":         "dispatching",
			},
		}, true, nil
	}
}

func dispatchOnce(t *testing.T, b Binding, intent map[string]any, attempt string, hooks Hooks) (map[string]any, bool, error) {
	t.Helper()
	br, err := OpenBroker(b)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = br.Close() }()
	return br.Dispatch(intent, attempt, admitAuth(t, intent, attempt), hooks)
}

func runLeaseGit(t *testing.T, b Binding, args ...string) {
	t.Helper()
	l, err := Open(b, true)
	if err != nil {
		t.Fatalf("Open(write=true): %v", err)
	}
	defer func() { _ = l.Close() }()
	if _, _, err := l.Run(nil, []int{0}, args...); err != nil {
		t.Fatalf("Lease.Run %v: %v", args, err)
	}
}

func reportToMap(t *testing.T, r Report) map[string]any {
	t.Helper()
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("json.Marshal(Report): %v", err)
	}
	m, err := codec.DecodeObject(raw)
	if err != nil {
		t.Fatalf("codec.DecodeObject(Report): %v", err)
	}
	return m
}

func assertReportMatchesMap(t *testing.T, got Report, want map[string]any) {
	t.Helper()
	gotBytes, err := codec.Encode(reportToMap(t, got))
	if err != nil {
		t.Fatalf("codec.Encode(got): %v", err)
	}
	wantBytes, err := codec.Encode(want)
	if err != nil {
		t.Fatalf("codec.Encode(want): %v", err)
	}
	if string(gotBytes) != string(wantBytes) {
		t.Fatalf("report mismatch\n got: %s\nwant: %s", gotBytes, wantBytes)
	}
}

func snapshotRepoFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s): %v", dir, err)
	}
	return out
}

func repoRootDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}
	return root
}

func runPythonObserve(t *testing.T, b Binding, intent map[string]any, attempt string) map[string]any {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"binding": b,
		"intent":  intent,
		"attempt": attempt,
	})
	if err != nil {
		t.Fatalf("json.Marshal python payload: %v", err)
	}
	refPy := filepath.Join(repoRootDir(t), "reference", "python")
	script := `import json, sys
sys.path.insert(0, sys.argv[1])
from purser.effects.git import GitRepository
req = json.loads(sys.stdin.read())
repo = GitRepository(req["binding"])
print(json.dumps(repo.observe(req["intent"], req["attempt"])))
`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-IB", "-c", script, refPy)
	cmd.Stdin = strings.NewReader(string(payload))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python3 observe failed: %v\n%s", err, out)
	}
	m, err := codec.DecodeObject([]byte(strings.TrimSpace(string(out))))
	if err != nil {
		t.Fatalf("decode python observe output: %v\n%s", err, out)
	}
	return m
}

func TestBrokerHelperProcess(t *testing.T) {
	defer guard(t)
	mode := os.Getenv("PURSER_GIT_BROKER_HELPER")
	if mode == "" {
		return
	}
	cfgPath := os.Getenv("PURSER_GIT_HELPER_CONFIG")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("helper ReadFile: %v", err)
	}
	var cfg struct {
		Binding Binding `json:"binding"`
		Attempt string  `json:"attempt"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("helper Unmarshal binding: %v", err)
	}
	doc, err := codec.DecodeObject(raw)
	if err != nil {
		t.Fatalf("helper DecodeObject: %v", err)
	}
	intent := doc["intent"].(map[string]any)

	br, err := OpenBroker(cfg.Binding)
	if err != nil {
		t.Fatalf("helper OpenBroker: %v", err)
	}
	signalCut := func() {
		_, _ = io.WriteString(os.Stdout, "PURSER_CUT\n")
		_ = os.Stdout.Sync()
		select {}
	}
	switch mode {
	case "after_authorization":
		_, _, err = br.Dispatch(intent, cfg.Attempt, admitAuth(t, intent, cfg.Attempt), Hooks{
			AfterAuthorization: signalCut,
		})
	case "after_write":
		_, _, err = br.Dispatch(intent, cfg.Attempt, admitAuth(t, intent, cfg.Attempt), Hooks{
			AfterWrite: signalCut,
		})
	case "hold_broker":
		signalCut()
	default:
		t.Fatalf("unknown helper mode %q", mode)
	}
	if err != nil {
		t.Fatalf("helper dispatch(%s): %v", mode, err)
	}
}

func startBrokerHelper(t *testing.T, mode string, b Binding, intent map[string]any, attempt string) *exec.Cmd {
	t.Helper()
	cfgPath := filepath.Join(canonicalDir(t), "helper-cfg.json")
	raw, err := json.Marshal(map[string]any{
		"binding": b,
		"intent":  intent,
		"attempt": attempt,
	})
	if err != nil {
		t.Fatalf("Marshal helper cfg: %v", err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatalf("WriteFile helper cfg: %v", err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBrokerHelperProcess$")
	cmd.Env = append(os.Environ(),
		"PURSER_GIT_BROKER_HELPER="+mode,
		"PURSER_GIT_HELPER_CONFIG="+cfgPath,
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start helper: %v", err)
	}

	ready := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) == "PURSER_CUT" {
				ready <- true
				return
			}
		}
		ready <- false
	}()

	select {
	case ok := <-ready:
		if !ok {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("helper %s exited before signaling PURSER_CUT: %s", mode, strings.TrimSpace(stderr.String()))
		}
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("timed out waiting for helper %s: %s", mode, strings.TrimSpace(stderr.String()))
	}
	return cmd
}

func killAndWait(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("Kill helper: %v", err)
	}
	_ = cmd.Wait()
}

func TestAC1_DispatchUpdatesBranchAndReceiptAtomically(t *testing.T) {
	defer guard(t)
	requireGit(t)

	parity := loadBrokerParity(t)
	lc := testvectors.Lifecycle()
	stage := newStageFixture(t, "sha1")
	branch := "refs/heads/purser-demo"

	t.Run("lifecycle_vector_and_atomic_dispatch", func(t *testing.T) {
		defer guard(t)
		vecImm := lc.ImmutableEffect
		vecIntent := vecImm["intent"].(map[string]any)
		vecDigest := vecImm["intent_digest"].(string)
		if got := mustIntentDigest(t, vecIntent); got != vecDigest {
			t.Fatalf("lifecycle immutable_effect digest = %q, want %q", got, vecDigest)
		}
		if vecDigest != parity.LifecycleImmutableEffect.IntentDigest {
			t.Fatalf("parity digest mismatch: %q vs %q", vecDigest, parity.LifecycleImmutableEffect.IntentDigest)
		}

		gitDir := filepath.Join(canonicalDir(t), "repo.git")
		b, err := Initialize(gitDir, "R-notify", branch, stage.gitDir, stage.c0, []string{stage.c1, stage.c2, stage.cMerge, stage.cEmpty})
		if err != nil {
			t.Fatalf("Initialize: %v", err)
		}

		intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c2)
		digest := mustIntentDigest(t, intent)
		receiptRef := "refs/purser/receipts/" + digest

		br, err := OpenBroker(b)
		if err != nil {
			t.Fatalf("OpenBroker: %v", err)
		}

		if _, err := OpenBroker(b); err == nil {
			t.Fatal("second OpenBroker succeeded while exclusive lease held")
		} else {
			requireCode(t, err, "repository_busy")
		}

		prep, err := br.Prepare(intent)
		if err != nil {
			_ = br.Close()
			t.Fatalf("Prepare(c0->c2): %v", err)
		}
		if prep.IntentDigest != digest || prep.RepositoryInstance != b.RepositoryInstance {
			_ = br.Close()
			t.Fatalf("Prepared = %+v, want digest=%q instance=%q", prep, digest, b.RepositoryInstance)
		}
		wantPaths := []string{"keep.txt", "renamed.txt", "to_rename.txt", "transient.txt"}
		if !slices.Equal(prep.ChangedPaths, wantPaths) {
			_ = br.Close()
			t.Fatalf("ChangedPaths = %v, want %v", prep.ChangedPaths, wantPaths)
		}

		receipt, issued, err := br.Dispatch(intent, "T1", admitAuth(t, intent, "T1"), Hooks{})
		if err != nil {
			_ = br.Close()
			t.Fatalf("Dispatch: %v", err)
		}
		if !issued || receipt["disposition"] != "admitted" {
			_ = br.Close()
			t.Fatalf("Dispatch = (%v, %v), want admitted+issued", receipt, issued)
		}

		if err := br.Close(); err != nil {
			t.Fatalf("Broker.Close: %v", err)
		}
		_, err = br.Prepare(intent)
		requireCode(t, err, "broker_lease_ended")
		_, _, err = br.Dispatch(intent, "T2", admitAuth(t, intent, "T2"), Hooks{})
		requireCode(t, err, "broker_lease_ended")

		l, err := Open(b, false)
		if err != nil {
			t.Fatalf("Open(write=false): %v", err)
		}
		defer func() { _ = l.Close() }()

		tip, ok, err := l.Ref(branch)
		if err != nil || !ok || tip != stage.c2 {
			t.Fatalf("Ref(%s) = (%q, %v, %v), want (%q, true, nil)", branch, tip, ok, err, stage.c2)
		}
		rcptOID, ok, err := l.Ref(receiptRef)
		if err != nil || !ok || rcptOID != stage.c2 {
			t.Fatalf("Ref(%s) = (%q, %v, %v), want (%q, true, nil)", receiptRef, rcptOID, ok, err, stage.c2)
		}

		msg := "purser.effect " + digest + " T1"
		bLog, err := l.Log(branch)
		if err != nil {
			t.Fatalf("Log(%s): %v", branch, err)
		}
		wantBranchLog := []LogEntry{
			{OID: stage.c0, Message: "purser.init " + b.RepositoryInstance},
			{OID: stage.c2, Message: msg},
		}
		if !slices.Equal(bLog, wantBranchLog) {
			t.Fatalf("branch Log = %+v, want %+v", bLog, wantBranchLog)
		}

		rLog, err := l.Log(receiptRef)
		if err != nil {
			t.Fatalf("Log(%s): %v", receiptRef, err)
		}
		wantReceiptLog := []LogEntry{{OID: stage.c2, Message: msg}}
		if !slices.Equal(rLog, wantReceiptLog) {
			t.Fatalf("receipt Log = %+v, want %+v", rLog, wantReceiptLog)
		}
	})

	t.Run("sha256_and_empty_delta", func(t *testing.T) {
		defer guard(t)
		src256 := newStageFixture(t, "sha256")
		gitDir := filepath.Join(canonicalDir(t), "repo256.git")
		b, err := Initialize(gitDir, "R-sha256", branch, src256.gitDir, src256.cMerge, []string{src256.cEmpty})
		if err != nil {
			t.Fatalf("Initialize sha256: %v", err)
		}
		intent := makeIntent("R-sha256", branch, "sha256", src256.cMerge, src256.cEmpty)
		br, err := OpenBroker(b)
		if err != nil {
			t.Fatalf("OpenBroker: %v", err)
		}
		defer func() { _ = br.Close() }()

		prep, err := br.Prepare(intent)
		if err != nil {
			t.Fatalf("Prepare empty delta: %v", err)
		}
		if len(prep.ChangedPaths) != 0 {
			t.Fatalf("ChangedPaths = %v, want empty", prep.ChangedPaths)
		}
		_, issued, err := br.Dispatch(intent, "T1", admitAuth(t, intent, "T1"), Hooks{})
		if err != nil || !issued {
			t.Fatalf("Dispatch sha256 = (issued=%v, err=%v)", issued, err)
		}
		if err := br.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		rpt, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Observe sha256: %v", err)
		}
		if rpt.State != "confirmed_happened" || rpt.Reason != "protected_receipt_verified" || rpt.ReceiptTarget == nil || *rpt.ReceiptTarget != src256.cEmpty || len(*rpt.ReceiptTarget) != 64 {
			t.Fatalf("unexpected sha256 Report: %+v", rpt)
		}
	})

	t.Run("prepare_and_dispatch_validation_rejections", func(t *testing.T) {
		defer guard(t)
		gitDir := filepath.Join(canonicalDir(t), "val.git")
		b, err := Initialize(gitDir, "R-notify", branch, stage.gitDir, stage.c0, []string{stage.c1, stage.c2, stage.cMerge, stage.cBadPath})
		if err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		br, err := OpenBroker(b)
		if err != nil {
			t.Fatalf("OpenBroker: %v", err)
		}
		defer func() { _ = br.Close() }()

		// Merge reachability check (left.txt and right.txt, even though right.txt was deleted before merge).
		mergeIntent := makeIntent("R-notify", branch, "sha1", stage.c2, stage.cMerge)
		// Move branch to c2 first so Prepare on c2->cMerge passes precondition.
		_ = br.Close()
		runLeaseGit(t, b, "update-ref", "-m", "advance to c2", branch, stage.c2, stage.c0)
		br, err = OpenBroker(b)
		if err != nil {
			t.Fatalf("reopen broker: %v", err)
		}
		defer func() { _ = br.Close() }()

		prepMerge, err := br.Prepare(mergeIntent)
		if err != nil {
			t.Fatalf("Prepare(c2->cMerge): %v", err)
		}
		if !slices.Equal(prepMerge.ChangedPaths, []string{"left.txt", "right.txt"}) {
			t.Fatalf("merge ChangedPaths = %v, want [left.txt right.txt]", prepMerge.ChangedPaths)
		}

		// Parity intent probes.
		for _, probe := range parity.IntentProbes {
			if !probe.OK {
				_, err := br.Prepare(probe.Intent)
				requireCode(t, err, probe.Error)
				_, _, err = br.Dispatch(probe.Intent, "T1", admitAuth(t, probe.Intent, "T1"), Hooks{})
				requireCode(t, err, probe.Error)
				_, err = Observe(b, probe.Intent, "T1")
				requireCode(t, err, probe.Error)
			}
		}
		// Nil intent check.
		_, err = br.Prepare(nil)
		requireCode(t, err, "invalid_git_intent")
		_, err = Observe(b, nil, "T1")
		requireCode(t, err, "invalid_git_intent")

		// Parity attempt probes.
		validIntent := makeIntent("R-notify", branch, "sha1", stage.c2, stage.cMerge)
		for _, probe := range parity.AttemptProbes {
			if !probe.OK {
				_, _, err := br.Dispatch(validIntent, probe.Attempt, admitAuth(t, validIntent, probe.Attempt), Hooks{})
				requireCode(t, err, probe.Error)
				_, err = Observe(b, validIntent, probe.Attempt)
				requireCode(t, err, probe.Error)
			}
		}

		// Scope, commit, ancestry, precondition, bad path checks.
		cases := []struct {
			name    string
			intent  map[string]any
			wantErr string
		}{
			{
				name:    "wrong_repository",
				intent:  func() map[string]any { m := cloneMap(validIntent); m["repository"] = "R-other"; return m }(),
				wantErr: "repository_resource_mismatch",
			},
			{
				name:    "wrong_branch",
				intent:  func() map[string]any { m := cloneMap(validIntent); m["resource"] = "refs/heads/other"; return m }(),
				wantErr: "repository_resource_mismatch",
			},
			{
				name:    "wrong_object_format",
				intent:  makeIntent("R-notify", branch, "sha256", strings.Repeat("a", 64), strings.Repeat("b", 64)),
				wantErr: "object_format_mismatch",
			},
			{
				name:    "target_blob_not_a_commit",
				intent:  makeIntent("R-notify", branch, "sha1", stage.c2, stage.blobOID),
				wantErr: "not_a_commit",
			},
			{
				name:    "old_blob_not_a_commit",
				intent:  makeIntent("R-notify", branch, "sha1", stage.blobOID, stage.c2),
				wantErr: "not_a_commit",
			},
			{
				name:    "missing_target_object",
				intent:  makeIntent("R-notify", branch, "sha1", stage.c2, strings.Repeat("f", 40)),
				wantErr: "git_command_failed",
			},
			{
				name:    "same_commit_ancestry",
				intent:  makeIntent("R-notify", branch, "sha1", stage.c2, stage.c2),
				wantErr: "invalid_candidate_ancestry",
			},
			{
				name:    "reversed_ancestry",
				intent:  makeIntent("R-notify", branch, "sha1", stage.c2, stage.c0),
				wantErr: "invalid_candidate_ancestry",
			},
			{
				name:    "branch_precondition_changed",
				intent:  makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1),
				wantErr: "branch_precondition_changed",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				_, err := br.Prepare(tc.intent)
				requireCode(t, err, tc.wantErr)
			})
		}

		t.Run("unrepresentable_git_path", func(t *testing.T) {
			defer guard(t)
			bBad, err := Initialize(filepath.Join(canonicalDir(t), "badpath.git"), "R-notify", branch, stage.gitDir, stage.c0, []string{stage.cBadPath})
			if err != nil {
				t.Fatalf("Initialize badpath: %v", err)
			}
			brBad, err := OpenBroker(bBad)
			if err != nil {
				t.Fatalf("OpenBroker badpath: %v", err)
			}
			defer func() { _ = brBad.Close() }()
			_, err = brBad.Prepare(makeIntent("R-notify", branch, "sha1", stage.c0, stage.cBadPath))
			requireCode(t, err, "unrepresentable_git_path")
		})

		// Dispatch validIntent, then re-Prepare same intent -> receipt_already_exists.
		if _, issued, err := br.Dispatch(validIntent, "T1", admitAuth(t, validIntent, "T1"), Hooks{}); err != nil || !issued {
			t.Fatalf("Dispatch: issued=%v err=%v", issued, err)
		}
		_, err = br.Prepare(validIntent)
		requireCode(t, err, "receipt_already_exists")
	})
}

func TestAC2_InterruptionBeforeGitConfirmedAbsent(t *testing.T) {
	defer guard(t)
	requireGit(t)

	stage := newStageFixture(t, "sha1")
	branch := "refs/heads/purser-demo"
	b, err := Initialize(filepath.Join(canonicalDir(t), "repo.git"), "R-notify", branch, stage.gitDir, stage.c0, []string{stage.c1})
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)

	t.Run("initial_quiescent_absent", func(t *testing.T) {
		defer guard(t)
		rpt, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Observe: %v", err)
		}
		if rpt.State != "confirmed_absent" || rpt.Reason != "quiescent_no_application" ||
			!rpt.WriterQuiescent || !rpt.HistoryIntact ||
			rpt.BranchTip == nil || *rpt.BranchTip != stage.c0 ||
			rpt.ReceiptTarget != nil ||
			rpt.MatchingTransitions == nil || *rpt.MatchingTransitions != 0 {
			t.Fatalf("unexpected initial report: %+v", rpt)
		}
	})

	t.Run("sigkill_after_authorization_before_git", func(t *testing.T) {
		defer guard(t)
		cmd := startBrokerHelper(t, "after_authorization", b, intent, "T1")

		// While the child broker holds the exclusive lease, Observe sees writer_may_still_apply.
		pending, err := Observe(b, intent, "T1")
		if err != nil {
			killAndWait(t, cmd)
			t.Fatalf("Observe while paused: %v", err)
		}
		if pending.State != "pending" || pending.Reason != "writer_may_still_apply" || pending.WriterQuiescent {
			killAndWait(t, cmd)
			t.Fatalf("expected pending/writer_may_still_apply while broker active, got %+v", pending)
		}

		killAndWait(t, cmd)

		rpt, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Observe after kill: %v", err)
		}
		if rpt.State != "confirmed_absent" || rpt.Reason != "quiescent_no_application" ||
			!rpt.WriterQuiescent || !rpt.HistoryIntact ||
			rpt.BranchTip == nil || *rpt.BranchTip != stage.c0 ||
			rpt.ReceiptTarget != nil ||
			rpt.MatchingTransitions == nil || *rpt.MatchingTransitions != 0 {
			t.Fatalf("unexpected report after pre-write kill: %+v", rpt)
		}

		// Fresh reauthorization on T2 succeeds after confirmed absence.
		_, issued, err := dispatchOnce(t, b, intent, "T2", Hooks{})
		if err != nil || !issued {
			t.Fatalf("reauthorized Dispatch T2: issued=%v err=%v", issued, err)
		}
		after, err := Observe(b, intent, "T2")
		if err != nil {
			t.Fatalf("Observe T2: %v", err)
		}
		if after.State != "confirmed_happened" || after.Reason != "protected_receipt_verified" {
			t.Fatalf("unexpected T2 report: %+v", after)
		}
	})

	t.Run("hook_closes_broker_before_git", func(t *testing.T) {
		defer guard(t)
		b2, err := Initialize(filepath.Join(canonicalDir(t), "repo2.git"), "R-notify", branch, stage.gitDir, stage.c0, []string{stage.c1})
		if err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		br, err := OpenBroker(b2)
		if err != nil {
			t.Fatalf("OpenBroker: %v", err)
		}
		_, _, err = br.Dispatch(intent, "T1", admitAuth(t, intent, "T1"), Hooks{
			AfterAuthorization: func() { _ = br.Close() },
		})
		requireCode(t, err, "broker_lease_ended")

		rpt, err := Observe(b2, intent, "T1")
		if err != nil {
			t.Fatalf("Observe: %v", err)
		}
		if rpt.State != "confirmed_absent" || rpt.Reason != "quiescent_no_application" {
			t.Fatalf("unexpected report: %+v", rpt)
		}
	})
}

func TestAC3_InterruptionAfterGitConfirmedHappened(t *testing.T) {
	defer guard(t)
	requireGit(t)

	stage := newStageFixture(t, "sha1")
	branch := "refs/heads/purser-demo"
	b, err := Initialize(filepath.Join(canonicalDir(t), "repo.git"), "R-notify", branch, stage.gitDir, stage.c0, []string{stage.c1})
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)

	cmd := startBrokerHelper(t, "after_write", b, intent, "T1")

	pending, err := Observe(b, intent, "T1")
	if err != nil {
		killAndWait(t, cmd)
		t.Fatalf("Observe while paused: %v", err)
	}
	if pending.State != "pending" || pending.Reason != "writer_may_still_apply" || pending.WriterQuiescent {
		killAndWait(t, cmd)
		t.Fatalf("expected pending/writer_may_still_apply, got %+v", pending)
	}

	killAndWait(t, cmd)

	rpt, err := Observe(b, intent, "T1")
	if err != nil {
		t.Fatalf("Observe after write kill: %v", err)
	}
	if rpt.State != "confirmed_happened" || rpt.Reason != "protected_receipt_verified" ||
		!rpt.WriterQuiescent || !rpt.HistoryIntact ||
		rpt.BranchTip == nil || *rpt.BranchTip != stage.c1 ||
		rpt.ReceiptTarget == nil || *rpt.ReceiptTarget != stage.c1 ||
		rpt.MatchingTransitions == nil || *rpt.MatchingTransitions != 1 {
		t.Fatalf("unexpected report after post-write kill: %+v", rpt)
	}

	// Observing with a different attempt must report pending/receipt_attempt_mismatch.
	other, err := Observe(b, intent, "T2")
	if err != nil {
		t.Fatalf("Observe T2: %v", err)
	}
	if other.State != "pending" || other.Reason != "receipt_attempt_mismatch" ||
		!other.WriterQuiescent || !other.HistoryIntact ||
		other.MatchingTransitions == nil || *other.MatchingTransitions != 0 {
		t.Fatalf("unexpected T2 report: %+v", other)
	}
}

func TestAC4_PendingOnBusyWriterRewrittenHistoryReplacedRepoOrLock(t *testing.T) {
	defer guard(t)
	requireGit(t)

	stage := newStageFixture(t, "sha1")
	branch := "refs/heads/purser-demo"
	newRepo := func(t *testing.T, cands ...string) (string, Binding) {
		t.Helper()
		parent := canonicalDir(t)
		b, err := Initialize(filepath.Join(parent, "repo.git"), "R-notify", branch, stage.gitDir, stage.c0, cands)
		if err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		return parent, b
	}

	t.Run("concurrent_writer_lock", func(t *testing.T) {
		defer guard(t)
		_, b := newRepo(t, stage.c1)
		intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)

		cmd := startBrokerHelper(t, "hold_broker", b, intent, "T1")
		rpt, err := Observe(b, intent, "T1")
		if err != nil {
			killAndWait(t, cmd)
			t.Fatalf("Observe: %v", err)
		}
		if rpt.State != "pending" || rpt.Reason != "writer_may_still_apply" ||
			rpt.WriterQuiescent || rpt.HistoryIntact || rpt.MatchingTransitions != nil {
			killAndWait(t, cmd)
			t.Fatalf("unexpected busy report: %+v", rpt)
		}
		killAndWait(t, cmd)

		after, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Observe after release: %v", err)
		}
		if after.State != "confirmed_absent" || after.Reason != "quiescent_no_application" {
			t.Fatalf("unexpected post-release report: %+v", after)
		}
	})

	t.Run("replaced_repository_path_and_fd_pinning", func(t *testing.T) {
		defer guard(t)
		parent, b := newRepo(t, stage.c1)
		intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)

		moved := filepath.Join(parent, "moved.git")
		if err := os.Rename(b.GitDir, moved); err != nil {
			t.Fatalf("Rename to moved: %v", err)
		}
		if _, err := Initialize(b.GitDir, "R-notify", branch, stage.gitDir, stage.c0, []string{stage.c1}); err != nil {
			t.Fatalf("Initialize replacement: %v", err)
		}
		rpt, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Observe replaced repo: %v", err)
		}
		if rpt.State != "pending" || rpt.Reason != "repository_instance_mismatch" || rpt.WriterQuiescent {
			t.Fatalf("expected pending/repository_instance_mismatch, got %+v", rpt)
		}

		// Swap back so b.GitDir is the original repo; then swap during AfterAuthorization!
		other := filepath.Join(parent, "other.git")
		if err := os.Rename(b.GitDir, other); err != nil {
			t.Fatalf("Rename replacement to other: %v", err)
		}
		if err := os.Rename(moved, b.GitDir); err != nil {
			t.Fatalf("Rename moved back: %v", err)
		}

		_, issued, err := dispatchOnce(t, b, intent, "T1", Hooks{
			AfterAuthorization: func() {
				if err := os.Rename(b.GitDir, moved); err != nil {
					t.Fatalf("hook Rename -> moved: %v", err)
				}
				if err := os.Rename(other, b.GitDir); err != nil {
					t.Fatalf("hook Rename other -> b.GitDir: %v", err)
				}
			},
		})
		if err != nil || !issued {
			t.Fatalf("Dispatch with path swap: issued=%v err=%v", issued, err)
		}

		// Replacement repo at b.GitDir must be untouched at c0.
		if got := runHostGit(t, b.GitDir, nil, "show-ref", "--verify", "--hash", branch); got != stage.c0 {
			t.Fatalf("replacement repo was modified to %s, want %s", got, stage.c0)
		}
		// Restore original repo to b.GitDir and confirm it received the transaction.
		if err := os.Rename(b.GitDir, other); err != nil {
			t.Fatalf("Rename other back: %v", err)
		}
		if err := os.Rename(moved, b.GitDir); err != nil {
			t.Fatalf("Rename original back: %v", err)
		}
		okRpt, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Observe restored original: %v", err)
		}
		if okRpt.State != "confirmed_happened" || okRpt.Reason != "protected_receipt_verified" {
			t.Fatalf("expected confirmed_happened on original fd, got %+v", okRpt)
		}
	})

	t.Run("leftover_native_lock", func(t *testing.T) {
		defer guard(t)
		_, b := newRepo(t, stage.c1)
		intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)

		lockPath := filepath.Join(b.GitDir, "reftable", "tables.list.lock")
		if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
			t.Fatalf("WriteFile lock: %v", err)
		}
		rpt, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Observe with lock: %v", err)
		}
		if rpt.State != "pending" || rpt.Reason != "native_transaction_unfinished" || rpt.WriterQuiescent {
			t.Fatalf("expected pending/native_transaction_unfinished, got %+v", rpt)
		}
		if err := os.Remove(lockPath); err != nil {
			t.Fatalf("Remove lock: %v", err)
		}
		clean, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Observe after lock removal: %v", err)
		}
		if clean.State != "confirmed_absent" {
			t.Fatalf("expected confirmed_absent after lock removal, got %+v", clean)
		}
	})

	t.Run("rewritten_history_and_receipt_anomalies", func(t *testing.T) {
		defer guard(t)

		checkPending := func(t *testing.T, b Binding, intent map[string]any, attempt, wantReason string) Report {
			t.Helper()
			rpt, err := Observe(b, intent, attempt)
			if err != nil {
				t.Fatalf("Observe: %v", err)
			}
			if rpt.State != "pending" || rpt.Reason != wantReason {
				t.Fatalf("Observe = (state=%q, reason=%q), want (pending, %q); report=%+v", rpt.State, rpt.Reason, wantReason, rpt)
			}
			return rpt
		}

		// 1. Branch precondition changed without purser release.
		t.Run("branch_precondition_changed", func(t *testing.T) {
			defer guard(t)
			_, b := newRepo(t, stage.c1, stage.c2)
			runLeaseGit(t, b, "update-ref", "-m", "external move", branch, stage.c1, stage.c0)
			rpt := checkPending(t, b, makeIntent("R-notify", branch, "sha1", stage.c0, stage.c2), "T1", "branch_precondition_changed")
			if !rpt.WriterQuiescent || !rpt.HistoryIntact {
				t.Fatalf("expected quiescent+intact on branch_precondition_changed: %+v", rpt)
			}
		})

		// 2. Canonical branch missing.
		t.Run("canonical_branch_missing", func(t *testing.T) {
			defer guard(t)
			_, b := newRepo(t, stage.c1)
			runLeaseGit(t, b, "update-ref", "-d", branch)
			rpt := checkPending(t, b, makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1), "T1", "canonical_branch_missing")
			if rpt.BranchTip != nil || rpt.HistoryIntact {
				t.Fatalf("expected nil tip and history_intact=false: %+v", rpt)
			}
		})

		// 3. Branch history incomplete (wrong anchor message or deleted tip reflog).
		t.Run("branch_history_incomplete", func(t *testing.T) {
			defer guard(t)
			_, b := newRepo(t, stage.c1)
			runLeaseGit(t, b, "update-ref", "-d", branch)
			runLeaseGit(t, b, "update-ref", "--create-reflog", "-m", "forged init", branch, stage.c0)
			checkPending(t, b, makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1), "T1", "branch_history_incomplete")

			// Tip differs from newest remaining reflog entry.
			_, b2 := newRepo(t, stage.c1)
			runLeaseGit(t, b2, "update-ref", "-m", "move", branch, stage.c1, stage.c0)
			runLeaseGit(t, b2, "reflog", "delete", branch+"@{0}")
			checkPending(t, b2, makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1), "T1", "branch_history_incomplete")
		})

		// 4. Unexpected branch transition (rewind).
		t.Run("unexpected_branch_transition", func(t *testing.T) {
			defer guard(t)
			_, b := newRepo(t, stage.c1)
			runLeaseGit(t, b, "update-ref", "-m", "move", branch, stage.c1, stage.c0)
			runLeaseGit(t, b, "update-ref", "-m", "rewind", branch, stage.c0, stage.c1)
			checkPending(t, b, makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1), "T1", "unexpected_branch_transition")
		})

		// 5. Unknown branch writer (malformed purser.* reflog message).
		t.Run("unknown_branch_writer", func(t *testing.T) {
			defer guard(t)
			intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)
			digest := mustIntentDigest(t, intent)
			badMsgs := []string{
				"purser.other " + digest + " T1",
				"purser.init wrong",
				"purser.effect notahash T1",
				"purser.effect " + digest + " 1bad",
				"purser.effect " + digest + " T1 extra",
			}
			for _, msg := range badMsgs {
				_, b := newRepo(t, stage.c1)
				runLeaseGit(t, b, "update-ref", "-m", msg, branch, stage.c1, stage.c0)
				checkPending(t, b, intent, "T1", "unknown_branch_writer")
			}
		})

		// 6. Duplicate intent transition in branch reflog.
		t.Run("duplicate_intent_transition", func(t *testing.T) {
			defer guard(t)
			_, b := newRepo(t, stage.c1, stage.c2)
			intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)
			digest := mustIntentDigest(t, intent)
			if _, _, err := dispatchOnce(t, b, intent, "T1", Hooks{}); err != nil {
				t.Fatalf("Dispatch: %v", err)
			}
			runLeaseGit(t, b, "update-ref", "-m", "purser.effect "+digest+" T1", branch, stage.c2, stage.c1)
			checkPending(t, b, intent, "T1", "duplicate_intent_transition")
		})

		// 7. Receipt target mismatch, receipt history inconsistent, symbolic receipt, history unreadable.
		t.Run("receipt_anomalies_and_unreadable_history", func(t *testing.T) {
			defer guard(t)
			_, b := newRepo(t, stage.c1, stage.c2)
			intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)
			digest := mustIntentDigest(t, intent)
			receiptRef := "refs/purser/receipts/" + digest
			if _, _, err := dispatchOnce(t, b, intent, "T1", Hooks{}); err != nil {
				t.Fatalf("Dispatch: %v", err)
			}

			// Alter receipt target -> receipt_target_mismatch.
			runLeaseGit(t, b, "update-ref", "-m", "alter receipt", receiptRef, stage.c0, stage.c1)
			checkPending(t, b, intent, "T1", "receipt_target_mismatch")

			// Restore receipt target (now 2 reflog entries) -> receipt_history_inconsistent.
			runLeaseGit(t, b, "update-ref", "-m", "restore receipt", receiptRef, stage.c1, stage.c0)
			checkPending(t, b, intent, "T1", "receipt_history_inconsistent")

			// Delete receipt while branch reflog has release -> receipt_history_inconsistent.
			runLeaseGit(t, b, "update-ref", "-d", receiptRef)
			checkPending(t, b, intent, "T1", "receipt_history_inconsistent")

			// Symbolic receipt ref -> symbolic_git_ref, and verify Observe writes zero bytes.
			runLeaseGit(t, b, "symbolic-ref", receiptRef, "refs/heads/missing")
			beforeFiles := snapshotRepoFiles(t, b.GitDir)
			checkPending(t, b, intent, "T1", "symbolic_git_ref")
			afterFiles := snapshotRepoFiles(t, b.GitDir)
			if len(beforeFiles) != len(afterFiles) {
				t.Fatalf("Observe altered repo file count: %d -> %d", len(beforeFiles), len(afterFiles))
			}
			for k, v := range beforeFiles {
				if afterFiles[k] != v {
					t.Fatalf("Observe modified repo file %s", k)
				}
			}

			// Extra unrelated receipt ref -> receipt_history_inconsistent.
			_, bExtra := newRepo(t, stage.c1)
			runLeaseGit(t, bExtra, "update-ref", "--create-reflog", "-m", "stray", "refs/purser/receipts/"+strings.Repeat("a", 64), stage.c0)
			checkPending(t, bExtra, intent, "T1", "receipt_history_inconsistent")

			// Receipt transition mismatch: reflog claims digest of c1->c2, but transition was c0->c1.
			_, bTrans := newRepo(t, stage.c1, stage.c2)
			intentC1C2 := makeIntent("R-notify", branch, "sha1", stage.c1, stage.c2)
			dC1C2 := mustIntentDigest(t, intentC1C2)
			msg := "purser.effect " + dC1C2 + " T1"
			tx := "start\nupdate " + branch + " " + stage.c1 + " " + stage.c0 + "\ncreate refs/purser/receipts/" + dC1C2 + " " + stage.c1 + "\nprepare\ncommit\n"
			l, err := Open(bTrans, true)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			if _, _, err := l.Run([]byte(tx), []int{0}, "update-ref", "--no-deref", "--stdin", "--create-reflog", "-m", msg); err != nil {
				_ = l.Close()
				t.Fatalf("update-ref: %v", err)
			}
			_ = l.Close()
			checkPending(t, bTrans, intentC1C2, "T1", "receipt_transition_mismatch")

			// Non-UTF-8 reflog message -> history_unreadable.
			_, bBadLog := newRepo(t, stage.c1)
			runLeaseGit(t, bBadLog, "update-ref", "-m", "bad\xffmsg", branch, stage.c1, stage.c0)
			checkPending(t, bBadLog, intent, "T1", "history_unreadable")

			// Tampered config -> repository_configuration_changed.
			_, bCfg := newRepo(t, stage.c1)
			cfgPath := filepath.Join(bCfg.GitDir, "config")
			origCfg, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatalf("ReadFile config: %v", err)
			}
			if err := os.WriteFile(cfgPath, append(origCfg, []byte("\n# tamper\n")...), 0o644); err != nil {
				t.Fatalf("WriteFile config: %v", err)
			}
			checkPending(t, bCfg, intent, "T1", "repository_configuration_changed")
		})
	})

	t.Run("observe_never_writes_bytes_on_healthy_repo", func(t *testing.T) {
		defer guard(t)
		_, b := newRepo(t, stage.c1)
		intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)
		if _, _, err := dispatchOnce(t, b, intent, "T1", Hooks{}); err != nil {
			t.Fatalf("Dispatch: %v", err)
		}
		before := snapshotRepoFiles(t, b.GitDir)
		rpt, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Observe: %v", err)
		}
		if rpt.State != "confirmed_happened" {
			t.Fatalf("unexpected state: %+v", rpt)
		}
		after := snapshotRepoFiles(t, b.GitDir)
		if len(before) != len(after) {
			t.Fatalf("file count changed: %d -> %d", len(before), len(after))
		}
		for k, v := range before {
			if after[k] != v {
				t.Fatalf("Observe modified repo file %s", k)
			}
		}
	})
}

func TestAC5_LaterFastForwardPreservesAttribution(t *testing.T) {
	defer guard(t)
	requireGit(t)

	stage := newStageFixture(t, "sha1")
	branch := "refs/heads/purser-demo"
	b, err := Initialize(filepath.Join(canonicalDir(t), "repo.git"), "R-notify", branch, stage.gitDir, stage.c0, []string{stage.c1, stage.c2, stage.cMerge})
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	intent1 := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)
	if _, issued, err := dispatchOnce(t, b, intent1, "T1", Hooks{}); err != nil || !issued {
		t.Fatalf("Dispatch intent1: issued=%v err=%v", issued, err)
	}

	// Non-purser fast-forward to c2.
	runLeaseGit(t, b, "update-ref", "-m", "legitimate later advance", branch, stage.c2, stage.c1)

	rpt1, err := Observe(b, intent1, "T1")
	if err != nil {
		t.Fatalf("Observe intent1 after fast-forward: %v", err)
	}
	if rpt1.State != "confirmed_happened" || rpt1.Reason != "protected_receipt_verified" ||
		!rpt1.WriterQuiescent || !rpt1.HistoryIntact ||
		rpt1.BranchTip == nil || *rpt1.BranchTip != stage.c2 ||
		rpt1.ReceiptTarget == nil || *rpt1.ReceiptTarget != stage.c1 ||
		rpt1.MatchingTransitions == nil || *rpt1.MatchingTransitions != 1 {
		t.Fatalf("unexpected intent1 report after later fast-forward: %+v", rpt1)
	}

	// Subsequent purser.effect dispatch on the same branch (c2 -> cMerge).
	intent2 := makeIntent("R-notify", branch, "sha1", stage.c2, stage.cMerge)
	intent2["effect"] = "F-publish-2"
	if _, issued, err := dispatchOnce(t, b, intent2, "T2", Hooks{}); err != nil || !issued {
		t.Fatalf("Dispatch intent2: issued=%v err=%v", issued, err)
	}

	rpt1Again, err := Observe(b, intent1, "T1")
	if err != nil {
		t.Fatalf("Observe intent1 after intent2: %v", err)
	}
	if rpt1Again.State != "confirmed_happened" ||
		rpt1Again.BranchTip == nil || *rpt1Again.BranchTip != stage.cMerge ||
		rpt1Again.ReceiptTarget == nil || *rpt1Again.ReceiptTarget != stage.c1 {
		t.Fatalf("unexpected intent1 report after intent2: %+v", rpt1Again)
	}

	rpt2, err := Observe(b, intent2, "T2")
	if err != nil {
		t.Fatalf("Observe intent2: %v", err)
	}
	if rpt2.State != "confirmed_happened" || rpt2.Reason != "protected_receipt_verified" ||
		rpt2.BranchTip == nil || *rpt2.BranchTip != stage.cMerge ||
		rpt2.ReceiptTarget == nil || *rpt2.ReceiptTarget != stage.cMerge ||
		rpt2.MatchingTransitions == nil || *rpt2.MatchingTransitions != 1 {
		t.Fatalf("unexpected intent2 report: %+v", rpt2)
	}
}

func TestAC6_ReplayFalseAndAuthorizationMismatch(t *testing.T) {
	defer guard(t)
	requireGit(t)

	stage := newStageFixture(t, "sha1")
	branch := "refs/heads/purser-demo"
	b, err := Initialize(filepath.Join(canonicalDir(t), "repo.git"), "R-notify", branch, stage.gitDir, stage.c0, []string{stage.c1, stage.c2})
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)
	digest := mustIntentDigest(t, intent)
	receiptRef := "refs/purser/receipts/" + digest

	assertUnchanged := func(t *testing.T) {
		t.Helper()
		l, err := Open(b, false)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer func() { _ = l.Close() }()
		tip, ok, err := l.Ref(branch)
		if err != nil || !ok || tip != stage.c0 {
			t.Fatalf("branch Ref = (%q, %v, %v), want (%q, true, nil)", tip, ok, err, stage.c0)
		}
		_, ok, err = l.Ref(receiptRef)
		if err != nil || ok {
			t.Fatalf("receipt Ref = (ok=%v, err=%v), want (false, nil)", ok, err)
		}
		logEntries, err := l.Log(branch)
		if err != nil || len(logEntries) != 1 {
			t.Fatalf("branch Log = (%+v, %v), want len 1", logEntries, err)
		}
	}

	t.Run("release_false_writes_nothing", func(t *testing.T) {
		defer guard(t)
		replayed := map[string]any{
			"disposition": "admitted",
			"details": map[string]any{
				"effect":        intent["effect"],
				"attempt":       "T1",
				"intent_digest": digest,
				"state":         "dispatching",
			},
		}
		br, err := OpenBroker(b)
		if err != nil {
			t.Fatalf("OpenBroker: %v", err)
		}
		defer func() { _ = br.Close() }()

		got, issued, err := br.Dispatch(intent, "T1", func(Prepared) (map[string]any, bool, error) {
			return replayed, false, nil
		}, Hooks{})
		if err != nil {
			t.Fatalf("Dispatch(release=false): %v", err)
		}
		if issued {
			t.Fatal("Dispatch(release=false) returned issued=true")
		}
		gotEnc, _ := codec.Encode(got)
		wantEnc, _ := codec.Encode(replayed)
		if string(gotEnc) != string(wantEnc) {
			t.Fatalf("receipt = %s, want %s", gotEnc, wantEnc)
		}
		_ = br.Close()
		assertUnchanged(t)
	})

	t.Run("authorization_mismatch_table", func(t *testing.T) {
		defer guard(t)
		baseDetails := func() map[string]any {
			return map[string]any{
				"effect":        intent["effect"],
				"attempt":       "T1",
				"intent_digest": digest,
				"state":         "dispatching",
			}
		}
		cases := []struct {
			name    string
			receipt map[string]any
		}{
			{name: "nil_receipt", receipt: nil},
			{name: "refused_disposition", receipt: map[string]any{"disposition": "refused", "details": baseDetails()}},
			{name: "missing_disposition", receipt: map[string]any{"details": baseDetails()}},
			{name: "missing_details", receipt: map[string]any{"disposition": "admitted"}},
			{name: "details_not_map", receipt: map[string]any{"disposition": "admitted", "details": "bad"}},
			{name: "wrong_effect", receipt: map[string]any{"disposition": "admitted", "details": func() map[string]any { d := baseDetails(); d["effect"] = "F-other"; return d }()}},
			{name: "wrong_attempt", receipt: map[string]any{"disposition": "admitted", "details": func() map[string]any { d := baseDetails(); d["attempt"] = "T2"; return d }()}},
			{name: "wrong_digest", receipt: map[string]any{"disposition": "admitted", "details": func() map[string]any { d := baseDetails(); d["intent_digest"] = strings.Repeat("0", 64); return d }()}},
			{name: "wrong_state", receipt: map[string]any{"disposition": "admitted", "details": func() map[string]any { d := baseDetails(); d["state"] = "confirmed_happened"; return d }()}},
			{name: "extra_detail_key", receipt: map[string]any{"disposition": "admitted", "details": func() map[string]any { d := baseDetails(); d["extra"] = "x"; return d }()}},
			{name: "missing_detail_key", receipt: map[string]any{"disposition": "admitted", "details": func() map[string]any { d := baseDetails(); delete(d, "state"); return d }()}},
		}
		br, err := OpenBroker(b)
		if err != nil {
			t.Fatalf("OpenBroker: %v", err)
		}
		defer func() { _ = br.Close() }()

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				_, issued, err := br.Dispatch(intent, "T1", func(Prepared) (map[string]any, bool, error) {
					return tc.receipt, true, nil
				}, Hooks{})
				requireCode(t, err, "authorization_mismatch")
				if issued {
					t.Fatal("issued=true on authorization_mismatch")
				}
			})
		}
		_ = br.Close()
		assertUnchanged(t)
	})

	t.Run("authorize_error_propagated", func(t *testing.T) {
		defer guard(t)
		br, err := OpenBroker(b)
		if err != nil {
			t.Fatalf("OpenBroker: %v", err)
		}
		defer func() { _ = br.Close() }()
		wantErr := errors.New("cutoff unavailable")
		_, issued, err := br.Dispatch(intent, "T1", func(Prepared) (map[string]any, bool, error) {
			return nil, false, wantErr
		}, Hooks{})
		if !errors.Is(err, wantErr) || issued {
			t.Fatalf("Dispatch(auth err) = (issued=%v, err=%v), want (false, %v)", issued, err, wantErr)
		}
		_ = br.Close()
		assertUnchanged(t)
	})

	t.Run("stale_cas_during_after_authorization", func(t *testing.T) {
		defer guard(t)
		_, issued, err := dispatchOnce(t, b, intent, "T1", Hooks{
			AfterAuthorization: func() {
				// Simulate an external concurrent move on the branch before update-ref commits.
				runHostGit(t, b.GitDir, nil, "update-ref", "-m", "concurrent move", branch, stage.c2, stage.c0)
			},
		})
		requireCode(t, err, "git_command_failed")
		if issued {
			t.Fatal("issued=true on stale CAS failure")
		}
		rpt, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Observe: %v", err)
		}
		if rpt.State != "pending" || rpt.Reason != "branch_precondition_changed" ||
			rpt.ReceiptTarget != nil || rpt.MatchingTransitions == nil || *rpt.MatchingTransitions != 0 {
			t.Fatalf("unexpected stale CAS report: %+v", rpt)
		}
	})
}

func TestAC7_ReportEqualsReferenceObserver(t *testing.T) {
	defer guard(t)
	requireGit(t)

	parity := loadBrokerParity(t)

	t.Run("report_json_shape_and_nulls", func(t *testing.T) {
		defer guard(t)
		// Verify Observe runs (hits stub before JSON checks) and Report marshaling matches reference 15 fields & nulls.
		stage := newStageFixture(t, "sha1")
		branch := "refs/heads/purser-demo"
		b, err := Initialize(filepath.Join(canonicalDir(t), "repo.git"), "R-parity", branch, stage.gitDir, stage.c0, []string{stage.c1})
		if err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		intent := makeIntent("R-parity", branch, "sha1", stage.c0, stage.c1)
		rpt, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Observe: %v", err)
		}
		if rpt.State != "confirmed_absent" {
			t.Fatalf("unexpected initial state: %+v", rpt)
		}

		for name, wantMap := range parity.ReadbackReports {
			raw, err := json.Marshal(wantMap)
			if err != nil {
				t.Fatalf("Marshal readback %s: %v", name, err)
			}
			var decoded Report
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("Unmarshal readback %s: %v", name, err)
			}
			assertReportMatchesMap(t, decoded, wantMap)
		}
		for _, snap := range parity.ReportSnapshots.Snapshots {
			raw, err := json.Marshal(snap.Report)
			if err != nil {
				t.Fatalf("Marshal snap %s: %v", snap.Name, err)
			}
			var decoded Report
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("Unmarshal snap %s: %v", snap.Name, err)
			}
			assertReportMatchesMap(t, decoded, snap.Report)
		}
	})

	t.Run("live_go_repo_compared_with_python_observe", func(t *testing.T) {
		defer guard(t)
		stage := newStageFixture(t, "sha1")
		branch := "refs/heads/purser-demo"
		parent := canonicalDir(t)
		b, err := Initialize(filepath.Join(parent, "repo.git"), "R-notify", branch, stage.gitDir, stage.c0, []string{stage.c1, stage.c2})
		if err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		intent := makeIntent("R-notify", branch, "sha1", stage.c0, stage.c1)

		compare := func(label string, b Binding, in map[string]any, attempt string) {
			t.Helper()
			got, err := Observe(b, in, attempt)
			if err != nil {
				t.Fatalf("%s Go Observe: %v", label, err)
			}
			want := runPythonObserve(t, b, in, attempt)
			assertReportMatchesMap(t, got, want)
		}

		compare("initial_absent", b, intent, "T1")
		compare("wrong_repo", b, func() map[string]any { m := cloneMap(intent); m["repository"] = "R-other"; return m }(), "T1")
		compare("wrong_branch", b, func() map[string]any { m := cloneMap(intent); m["resource"] = "refs/heads/other"; return m }(), "T1")
		compare("wrong_algo", b, makeIntent("R-notify", branch, "sha256", strings.Repeat("a", 64), strings.Repeat("b", 64)), "T1")
		compare("not_a_commit", b, makeIntent("R-notify", branch, "sha1", stage.c0, stage.blobOID), "T1")
		compare("same_commit_ancestry", b, makeIntent("R-notify", branch, "sha1", stage.c0, stage.c0), "T1")
		compare("precondition_changed", b, makeIntent("R-notify", branch, "sha1", stage.c1, stage.c2), "T1")

		// Concurrent writer active.
		cmd := startBrokerHelper(t, "hold_broker", b, intent, "T1")
		compare("writer_may_still_apply", b, intent, "T1")
		killAndWait(t, cmd)

		// Dispatch via Go broker, compare Go vs Python observe.
		if _, issued, err := dispatchOnce(t, b, intent, "T1", Hooks{}); err != nil || !issued {
			t.Fatalf("Dispatch: issued=%v err=%v", issued, err)
		}
		compare("after_dispatch", b, intent, "T1")
		compare("attempt_mismatch", b, intent, "T2")

		// Later legitimate fast-forward.
		runLeaseGit(t, b, "update-ref", "-m", "later fast forward", branch, stage.c2, stage.c1)
		compare("after_later_advance", b, intent, "T1")

		// Leftover native lock.
		lockPath := filepath.Join(b.GitDir, "reftable", "tables.list.lock")
		if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
			t.Fatalf("WriteFile lock: %v", err)
		}
		compare("native_transaction_unfinished", b, intent, "T1")
		if err := os.Remove(lockPath); err != nil {
			t.Fatalf("Remove lock: %v", err)
		}

		// Altered receipt target.
		receiptRef := "refs/purser/receipts/" + mustIntentDigest(t, intent)
		runLeaseGit(t, b, "update-ref", "-m", "alter receipt", receiptRef, stage.c0, stage.c1)
		compare("receipt_target_mismatch", b, intent, "T1")

		// Deleted receipt ref.
		runLeaseGit(t, b, "update-ref", "-d", receiptRef)
		compare("receipt_history_inconsistent", b, intent, "T1")

		// Replaced repository directory.
		moved := filepath.Join(parent, "moved.git")
		if err := os.Rename(b.GitDir, moved); err != nil {
			t.Fatalf("Rename: %v", err)
		}
		if _, err := Initialize(b.GitDir, "R-notify", branch, stage.gitDir, stage.c0, nil); err != nil {
			t.Fatalf("Initialize replacement: %v", err)
		}
		compare("repository_instance_mismatch", b, intent, "T1")
	})

	t.Run("python_written_repo_observed_by_go", func(t *testing.T) {
		defer guard(t)
		stage := newStageFixture(t, "sha1")
		branch := "refs/heads/purser-demo"
		repoDir := filepath.Join(canonicalDir(t), "pyrepo.git")
		intent := makeIntent("R-py", branch, "sha1", stage.c0, stage.c1)

		reqBytes, err := json.Marshal(map[string]any{
			"git_dir":    repoDir,
			"repository": "R-py",
			"branch":     branch,
			"source":     stage.gitDir,
			"c0":         stage.c0,
			"c1":         stage.c1,
			"c2":         stage.c2,
			"intent":     intent,
			"attempt":    "T1",
		})
		if err != nil {
			t.Fatalf("Marshal py req: %v", err)
		}
		refPy := filepath.Join(repoRootDir(t), "reference", "python")
		script := `import json, sys
sys.path.insert(0, sys.argv[1])
from purser.effects.git import GitRepository
from purser.kernel.wire import digest
req = json.loads(sys.stdin.read())
repo = GitRepository.initialize(req["git_dir"], req["repository"], req["branch"], req["source"], req["c0"], candidates=(req["c1"], req["c2"]))
intent = req["intent"]
attempt = req["attempt"]
def admit(prep):
    return {"disposition": "admitted", "details": {"effect": intent["effect"], "attempt": attempt, "intent_digest": digest("effect", intent), "state": "dispatching"}}, True
with repo.broker() as br:
    br.dispatch(intent, attempt, admit)
rpt = repo.observe(intent, attempt)
print(json.dumps({"binding": repo.binding, "report": rpt}))
`
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "python3", "-IB", "-c", script, refPy)
		cmd.Stdin = strings.NewReader(string(reqBytes))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("python3 initialize+dispatch failed: %v\n%s", err, out)
		}
		doc, err := codec.DecodeObject([]byte(strings.TrimSpace(string(out))))
		if err != nil {
			t.Fatalf("DecodeObject python output: %v", err)
		}
		bindBytes, err := json.Marshal(doc["binding"])
		if err != nil {
			t.Fatalf("Marshal binding: %v", err)
		}
		var b Binding
		if err := json.Unmarshal(bindBytes, &b); err != nil {
			t.Fatalf("Unmarshal Binding: %v", err)
		}
		wantReport := doc["report"].(map[string]any)
		gotReport, err := Observe(b, intent, "T1")
		if err != nil {
			t.Fatalf("Go Observe on Python repo: %v", err)
		}
		assertReportMatchesMap(t, gotReport, wantReport)
	})
}
