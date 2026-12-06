package git

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

func guard(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

func codeOf(err error) string {
	var ge *Error
	if errors.As(err, &ge) {
		return ge.Code
	}
	return ""
}

func requireCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want error %q, got nil", want)
	}
	if got := codeOf(err); got != want {
		t.Fatalf("want error code %q, got %q (%v)", want, got, err)
	}
}

func requireGit(t *testing.T) {
	t.Helper()
	ver, err := CheckGit()
	if err != nil {
		if codeOf(err) == "git_too_old" {
			t.Skipf("skipping: git older than %s (%v)", MinGitVersion, err)
		}
		t.Fatalf("CheckGit: %v", err)
	}
	if ver == "" {
		t.Fatal("CheckGit returned empty version")
	}
}

func canonicalDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	return d
}

func gitEnv() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Purser Test",
		"GIT_AUTHOR_EMAIL=test@purser.invalid",
		"GIT_COMMITTER_NAME=Purser Test",
		"GIT_COMMITTER_EMAIL=test@purser.invalid",
	}
}

func runHostGit(t *testing.T, dir string, stdin []byte, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitEnv()
	if stdin != nil {
		cmd.Stdin = strings.NewReader(string(stdin))
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func runHostGitRaw(t *testing.T, dir string, stdin []byte, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitEnv()
	if stdin != nil {
		cmd.Stdin = &byteReader{b: stdin}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

type byteReader struct {
	b []byte
	i int
}

func (r *byteReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, errors.New("EOF")
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}

func writeStageFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

type stageFixture struct {
	work     string
	gitDir   string
	c0       string
	c1       string
	c2       string
	cLeft    string
	cRight1  string
	cRight2  string
	cMerge   string
	cEmpty   string
	cBadPath string
	blobOID  string
}

func newStageFixture(t *testing.T, format string) stageFixture {
	t.Helper()
	root := canonicalDir(t)
	work := filepath.Join(root, "stage")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	runHostGit(t, work, nil, "init", "-q", "--object-format="+format, "--template=")
	writeStageFile(t, work, "keep.txt", "v0\n")
	writeStageFile(t, work, "to_rename.txt", "rename me\n")
	runHostGit(t, work, nil, "add", ".")
	runHostGit(t, work, nil, "commit", "-qm", "c0")
	c0 := runHostGit(t, work, nil, "rev-parse", "HEAD")
	blobOID := runHostGit(t, work, nil, "rev-parse", c0+":keep.txt")

	writeStageFile(t, work, "keep.txt", "v1\n")
	if err := os.Rename(filepath.Join(work, "to_rename.txt"), filepath.Join(work, "renamed.txt")); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	writeStageFile(t, work, "transient.txt", "temp\n")
	runHostGit(t, work, nil, "add", "-A")
	runHostGit(t, work, nil, "commit", "-qm", "c1 rename and transient")
	c1 := runHostGit(t, work, nil, "rev-parse", "HEAD")

	writeStageFile(t, work, "keep.txt", "v2\n")
	if err := os.Remove(filepath.Join(work, "transient.txt")); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	runHostGit(t, work, nil, "add", "-A")
	runHostGit(t, work, nil, "commit", "-qm", "c2 revert transient")
	c2 := runHostGit(t, work, nil, "rev-parse", "HEAD")

	runHostGit(t, work, nil, "checkout", "-q", "-b", "left", c2)
	writeStageFile(t, work, "left.txt", "left\n")
	runHostGit(t, work, nil, "add", "left.txt")
	runHostGit(t, work, nil, "commit", "-qm", "left")
	cLeft := runHostGit(t, work, nil, "rev-parse", "HEAD")

	runHostGit(t, work, nil, "checkout", "-q", "-b", "right", c2)
	writeStageFile(t, work, "right.txt", "right\n")
	runHostGit(t, work, nil, "add", "right.txt")
	runHostGit(t, work, nil, "commit", "-qm", "right add")
	cRight1 := runHostGit(t, work, nil, "rev-parse", "HEAD")

	if err := os.Remove(filepath.Join(work, "right.txt")); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	runHostGit(t, work, nil, "add", "-A")
	runHostGit(t, work, nil, "commit", "-qm", "right delete")
	cRight2 := runHostGit(t, work, nil, "rev-parse", "HEAD")

	runHostGit(t, work, nil, "checkout", "-q", "left")
	runHostGit(t, work, nil, "merge", "-qm", "merge right", "right")
	cMerge := runHostGit(t, work, nil, "rev-parse", "HEAD")

	runHostGit(t, work, nil, "commit", "-qm", "empty", "--allow-empty")
	cEmpty := runHostGit(t, work, nil, "rev-parse", "HEAD")

	// Build a tree with a non-UTF-8 filename purely in Git's object DB.
	var treeEntry []byte
	treeEntry = append(treeEntry, []byte("100644 blob "+blobOID+"\t")...)
	treeEntry = append(treeEntry, []byte("bad\xffpath.txt\x00")...)
	badTree := runHostGitRaw(t, work, treeEntry, "mktree", "-z")
	cBadPath := runHostGit(t, work, []byte("bad path\n"), "commit-tree", "-p", c0, badTree)

	return stageFixture{
		work:     work,
		gitDir:   filepath.Join(work, ".git"),
		c0:       c0,
		c1:       c1,
		c2:       c2,
		cLeft:    cLeft,
		cRight1:  cRight1,
		cRight2:  cRight2,
		cMerge:   cMerge,
		cEmpty:   cEmpty,
		cBadPath: cBadPath,
		blobOID:  blobOID,
	}
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestAC1_InitializeBareReftableAndRefuseExisting(t *testing.T) {
	defer guard(t)
	requireGit(t)

	stage := newStageFixture(t, "sha1")
	branch := "refs/heads/purser-demo"

	t.Run("creates_bare_reftable_with_init_reflog", func(t *testing.T) {
		defer guard(t)
		parent := canonicalDir(t)
		gitDir := filepath.Join(parent, "repo.git")
		candidates := []string{stage.c1, stage.c2, stage.cMerge}

		b, err := Initialize(gitDir, "R-init", branch, stage.gitDir, stage.c0, candidates)
		if err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		if err := ValidateBinding(b); err != nil {
			t.Fatalf("ValidateBinding: %v", err)
		}

		if b.V != 1 || b.Repository != "R-init" || b.GitDir != gitDir ||
			b.Resource != branch || b.Algorithm != "sha1" || b.InitialOID != stage.c0 {
			t.Fatalf("unexpected binding fields: %+v", b)
		}
		if len(b.Nonce) != 64 || len(b.ConfigSHA256) != 64 {
			t.Fatalf("unexpected hash lengths: nonce=%d config=%d", len(b.Nonce), len(b.ConfigSHA256))
		}
		inst, err := Instance(b)
		if err != nil || inst != b.RepositoryInstance {
			t.Fatalf("Instance = %q, %v; want %q", inst, err, b.RepositoryInstance)
		}

		info, err := os.Stat(gitDir)
		if err != nil {
			t.Fatalf("Stat(%s): %v", gitDir, err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("gitDir mode = %o, want 0700", info.Mode().Perm())
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			t.Fatalf("unexpected Stat sys type %T", info.Sys())
		}
		if b.Device != int64(st.Dev) || b.Inode != int64(st.Ino) {
			t.Fatalf("dev/ino = (%d,%d), want (%d,%d)", b.Device, b.Inode, st.Dev, st.Ino)
		}
		if gotCfg := sha256File(t, filepath.Join(gitDir, "config")); gotCfg != b.ConfigSHA256 {
			t.Fatalf("ConfigSHA256 = %q, want %q", b.ConfigSHA256, gotCfg)
		}

		// Save binding as JSON and reopen from the saved JSON.
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		savedPath := filepath.Join(parent, "binding.json")
		if err := os.WriteFile(savedPath, raw, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		loadedBytes, err := os.ReadFile(savedPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		var reopened Binding
		if err := json.Unmarshal(loadedBytes, &reopened); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}

		l, err := Open(reopened, false)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer func() { _ = l.Close() }()

		out, status, err := l.Run(nil, []int{0}, "rev-parse", "--is-bare-repository", "--show-object-format", "--show-ref-format")
		if err != nil || status != 0 {
			t.Fatalf("rev-parse: status=%d err=%v", status, err)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		wantLines := []string{"true", "sha1", "reftable"}
		if !slices.Equal(lines, wantLines) {
			t.Fatalf("rev-parse = %v, want %v", lines, wantLines)
		}

		for key, wantVal := range map[string]string{
			"core.logallrefupdates":      "always",
			"gc.reflogexpire":            "never",
			"gc.reflogexpireunreachable": "never",
		} {
			cfgOut, _, err := l.Run(nil, []int{0}, "config", "--local", "--get", key)
			if err != nil {
				t.Fatalf("config --get %s: %v", key, err)
			}
			if gotVal := strings.TrimSpace(string(cfgOut)); gotVal != wantVal {
				t.Fatalf("config %s = %q, want %q", key, gotVal, wantVal)
			}
		}

		oid, ok, err := l.Ref(branch)
		if err != nil || !ok || oid != stage.c0 {
			t.Fatalf("Ref(%s) = (%q, %v, %v); want (%q, true, nil)", branch, oid, ok, err, stage.c0)
		}
		entries, err := l.Log(branch)
		if err != nil {
			t.Fatalf("Log(%s): %v", branch, err)
		}
		wantEntry := LogEntry{OID: stage.c0, Message: "purser.init " + b.RepositoryInstance}
		if len(entries) != 1 || entries[0] != wantEntry {
			t.Fatalf("Log(%s) = %+v, want [%+v]", branch, entries, wantEntry)
		}

		for _, c := range append([]string{stage.c0}, candidates...) {
			if err := l.IsCommit(c); err != nil {
				t.Fatalf("IsCommit(%s): %v", c, err)
			}
		}
		requireCode(t, l.IsCommit(stage.blobOID), "not_a_commit")
		anc, err := l.Ancestor(stage.c0, stage.cMerge)
		if err != nil || !anc {
			t.Fatalf("Ancestor(c0, cMerge) = (%v, %v), want (true, nil)", anc, err)
		}
		anc, err = l.Ancestor(stage.cMerge, stage.c0)
		if err != nil || anc {
			t.Fatalf("Ancestor(cMerge, c0) = (%v, %v), want (false, nil)", anc, err)
		}
	})

	t.Run("sha256_repository", func(t *testing.T) {
		defer guard(t)
		src256 := newStageFixture(t, "sha256")
		gitDir := filepath.Join(canonicalDir(t), "repo256.git")
		b, err := Initialize(gitDir, "R-sha256", branch, src256.gitDir, src256.c0, []string{src256.c1})
		if err != nil {
			t.Fatalf("Initialize sha256: %v", err)
		}
		if b.Algorithm != "sha256" || len(b.InitialOID) != 64 {
			t.Fatalf("unexpected sha256 binding: %+v", b)
		}
		l, err := Open(b, false)
		if err != nil {
			t.Fatalf("Open sha256: %v", err)
		}
		defer func() { _ = l.Close() }()
		out, _, err := l.Run(nil, []int{0}, "rev-parse", "--show-object-format", "--show-ref-format")
		if err != nil {
			t.Fatalf("rev-parse: %v", err)
		}
		if got := strings.Split(strings.TrimSpace(string(out)), "\n"); !slices.Equal(got, []string{"sha256", "reftable"}) {
			t.Fatalf("rev-parse = %v, want [sha256 reftable]", got)
		}
	})

	t.Run("refuses_existing_directory", func(t *testing.T) {
		defer guard(t)
		parent := canonicalDir(t)
		existing := filepath.Join(parent, "existing.git")
		if err := os.Mkdir(existing, 0o700); err != nil {
			t.Fatalf("Mkdir: %v", err)
		}
		marker := filepath.Join(existing, "keep")
		if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		_, err := Initialize(existing, "R-exists", branch, stage.gitDir, stage.c0, nil)
		requireCode(t, err, "repository_already_exists")

		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("existing directory contents were modified: %v", err)
		}
	})

	t.Run("rejects_invalid_inputs", func(t *testing.T) {
		defer guard(t)
		parent := canonicalDir(t)
		cases := []struct {
			name       string
			gitDir     string
			repoID     string
			branch     string
			sourceDir  string
			initialOID string
			candidates []string
			wantErr    string
		}{
			{
				name: "bad_repo_id_empty", gitDir: filepath.Join(parent, "r1.git"),
				repoID: "", branch: branch, sourceDir: stage.gitDir, initialOID: stage.c0,
				wantErr: "invalid_repository_binding",
			},
			{
				name: "bad_repo_id_digit", gitDir: filepath.Join(parent, "r2.git"),
				repoID: "1bad", branch: branch, sourceDir: stage.gitDir, initialOID: stage.c0,
				wantErr: "invalid_repository_binding",
			},
			{
				name: "bad_branch_prefix", gitDir: filepath.Join(parent, "r3.git"),
				repoID: "R-bad", branch: "refs/tags/v1", sourceDir: stage.gitDir, initialOID: stage.c0,
				wantErr: "invalid_repository_binding",
			},
			{
				name: "bad_branch_ref_format", gitDir: filepath.Join(parent, "r4.git"),
				repoID: "R-bad", branch: "refs/heads/bad..name", sourceDir: stage.gitDir, initialOID: stage.c0,
				wantErr: "git_command_failed",
			},
			{
				name: "invalid_initial_oid", gitDir: filepath.Join(parent, "r5.git"),
				repoID: "R-bad", branch: branch, sourceDir: stage.gitDir, initialOID: strings.Repeat("z", 40),
				wantErr: "invalid_git_object",
			},
			{
				name: "wrong_len_initial_oid", gitDir: filepath.Join(parent, "r6.git"),
				repoID: "R-bad", branch: branch, sourceDir: stage.gitDir, initialOID: strings.Repeat("a", 64),
				wantErr: "invalid_git_object",
			},
			{
				name: "invalid_candidate_oid", gitDir: filepath.Join(parent, "r7.git"),
				repoID: "R-bad", branch: branch, sourceDir: stage.gitDir, initialOID: stage.c0,
				candidates: []string{strings.Repeat("g", 40)},
				wantErr:    "invalid_git_object",
			},
			{
				name: "blob_initial_oid", gitDir: filepath.Join(parent, "r8.git"),
				repoID: "R-bad", branch: branch, sourceDir: stage.gitDir, initialOID: stage.blobOID,
				wantErr: "not_a_commit",
			},
			{
				name: "blob_candidate_oid", gitDir: filepath.Join(parent, "r9.git"),
				repoID: "R-bad", branch: branch, sourceDir: stage.gitDir, initialOID: stage.c0,
				candidates: []string{stage.blobOID},
				wantErr:    "not_a_commit",
			},
			{
				name: "missing_initial_oid", gitDir: filepath.Join(parent, "r10.git"),
				repoID: "R-bad", branch: branch, sourceDir: stage.gitDir, initialOID: strings.Repeat("f", 40),
				wantErr: "git_command_failed",
			},
			{
				name: "missing_source_dir", gitDir: filepath.Join(parent, "r11.git"),
				repoID: "R-bad", branch: branch, sourceDir: filepath.Join(parent, "no-such-src"), initialOID: stage.c0,
				wantErr: "repository_unavailable",
			},
			{
				name: "missing_target_parent", gitDir: filepath.Join(parent, "missing-parent", "r12.git"),
				repoID: "R-bad", branch: branch, sourceDir: stage.gitDir, initialOID: stage.c0,
				wantErr: "repository_unavailable",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				_, err := Initialize(tc.gitDir, tc.repoID, tc.branch, tc.sourceDir, tc.initialOID, tc.candidates)
				requireCode(t, err, tc.wantErr)
			})
		}
	})
}

func TestAC2_InstanceAndBindingJSON(t *testing.T) {
	defer guard(t)

	raw, err := os.ReadFile(filepath.Join("testdata", "store", "bindings.json"))
	if err != nil {
		t.Fatalf("ReadFile bindings.json: %v", err)
	}
	var fixture struct {
		ReferenceBindings []struct {
			Name      string          `json:"name"`
			Binding   json.RawMessage `json:"binding"`
			Canonical string          `json:"canonical"`
		} `json:"reference_bindings"`
		ValidationProbes []struct {
			Name             string          `json:"name"`
			Binding          json.RawMessage `json:"binding"`
			ComputedInstance string          `json:"computed_instance"`
			OK               bool            `json:"ok"`
			Error            string          `json:"error"`
		} `json:"validation_probes"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("Unmarshal fixture: %v", err)
	}

	expectedKeys := []string{
		"algorithm", "config_sha256", "device", "git_dir", "initial_oid",
		"inode", "nonce", "repository", "repository_instance", "resource", "v",
	}

	t.Run("reference_bindings", func(t *testing.T) {
		defer guard(t)
		for _, entry := range fixture.ReferenceBindings {
			t.Run(entry.Name, func(t *testing.T) {
				defer guard(t)
				var b Binding
				if err := json.Unmarshal(entry.Binding, &b); err != nil {
					t.Fatalf("Unmarshal binding: %v", err)
				}
				got, err := Instance(b)
				if err != nil {
					t.Fatalf("Instance: %v", err)
				}
				if got != b.RepositoryInstance {
					t.Fatalf("Instance = %q, want reference %q", got, b.RepositoryInstance)
				}

				// Clearing RepositoryInstance must not alter Instance(b).
				bNoInst := b
				bNoInst.RepositoryInstance = ""
				got2, err := Instance(bNoInst)
				if err != nil || got2 != b.RepositoryInstance {
					t.Fatalf("Instance(without RepositoryInstance) = (%q, %v), want %q", got2, err, b.RepositoryInstance)
				}

				if err := ValidateBinding(b); err != nil {
					t.Fatalf("ValidateBinding: %v", err)
				}

				marshaled, err := json.Marshal(b)
				if err != nil {
					t.Fatalf("json.Marshal: %v", err)
				}
				obj, err := codec.DecodeObject(marshaled)
				if err != nil {
					t.Fatalf("codec.DecodeObject: %v", err)
				}
				if len(obj) != len(expectedKeys) {
					t.Fatalf("JSON key count = %d, want %d (%v)", len(obj), len(expectedKeys), obj)
				}
				for _, k := range expectedKeys {
					if _, ok := obj[k]; !ok {
						t.Fatalf("missing JSON key %q in %v", k, obj)
					}
				}
				canon, err := codec.Encode(obj)
				if err != nil {
					t.Fatalf("codec.Encode: %v", err)
				}
				if string(canon) != entry.Canonical {
					t.Fatalf("canonical JSON mismatch\n got: %s\nwant: %s", canon, entry.Canonical)
				}

				var roundTrip Binding
				if err := json.Unmarshal(marshaled, &roundTrip); err != nil {
					t.Fatalf("json.Unmarshal round-trip: %v", err)
				}
				if roundTrip != b {
					t.Fatalf("round-trip binding mismatch\n got: %+v\nwant: %+v", roundTrip, b)
				}
			})
		}
	})

	t.Run("validation_probes", func(t *testing.T) {
		defer guard(t)
		for _, p := range fixture.ValidationProbes {
			t.Run(p.Name, func(t *testing.T) {
				defer guard(t)
				var b Binding
				if err := json.Unmarshal(p.Binding, &b); err != nil {
					t.Fatalf("Unmarshal probe: %v", err)
				}
				gotInst, err := Instance(b)
				if err != nil {
					t.Fatalf("Instance: %v", err)
				}
				if gotInst != p.ComputedInstance {
					t.Fatalf("Instance = %q, want %q", gotInst, p.ComputedInstance)
				}
				err = ValidateBinding(b)
				if p.OK {
					if err != nil {
						t.Fatalf("ValidateBinding failed on valid probe: %v", err)
					}
					return
				}
				requireCode(t, err, p.Error)
			})
		}
	})
}

func TestAC3_LeaseRefusals(t *testing.T) {
	defer guard(t)
	requireGit(t)

	stage := newStageFixture(t, "sha1")
	branch := "refs/heads/purser-demo"

	newRepo := func(t *testing.T) (string, Binding) {
		t.Helper()
		parent := canonicalDir(t)
		gitDir := filepath.Join(parent, "repo.git")
		b, err := Initialize(gitDir, "R-lease", branch, stage.gitDir, stage.c0, nil)
		if err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		return parent, b
	}

	t.Run("invalid_binding", func(t *testing.T) {
		defer guard(t)
		_, b := newRepo(t)
		b.Nonce = strings.Repeat("f", 64)
		_, err := Open(b, false)
		requireCode(t, err, "invalid_repository_binding")
	})

	t.Run("flock_conflicts_and_shared_reads", func(t *testing.T) {
		defer guard(t)
		_, b := newRepo(t)

		writer, err := Open(b, true)
		if err != nil {
			t.Fatalf("Open(write=true): %v", err)
		}
		_, err = Open(b, true)
		requireCode(t, err, "repository_busy")

		_, err = Open(b, false)
		requireCode(t, err, "writer_may_still_apply")

		if err := writer.Close(); err != nil {
			t.Fatalf("writer.Close: %v", err)
		}

		r1, err := Open(b, false)
		if err != nil {
			t.Fatalf("Open(write=false) #1: %v", err)
		}
		r2, err := Open(b, false)
		if err != nil {
			_ = r1.Close()
			t.Fatalf("Open(write=false) #2: %v", err)
		}
		_, err = Open(b, true)
		requireCode(t, err, "repository_busy")

		_ = r2.Close()
		_ = r1.Close()
	})

	t.Run("replaced_path", func(t *testing.T) {
		defer guard(t)
		parent, b := newRepo(t)
		moved := filepath.Join(parent, "moved.git")
		if err := os.Rename(b.GitDir, moved); err != nil {
			t.Fatalf("Rename: %v", err)
		}
		if _, err := Initialize(b.GitDir, "R-other", branch, stage.gitDir, stage.c0, nil); err != nil {
			t.Fatalf("Initialize replacement: %v", err)
		}
		_, err := Open(b, false)
		requireCode(t, err, "repository_instance_mismatch")
	})

	t.Run("non_canonical_path", func(t *testing.T) {
		defer guard(t)
		parent := canonicalDir(t)
		realParent := filepath.Join(parent, "real")
		linkParent := filepath.Join(parent, "link")
		if err := os.Mkdir(realParent, 0o755); err != nil {
			t.Fatalf("Mkdir: %v", err)
		}
		if err := os.Symlink(realParent, linkParent); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		b, err := Initialize(filepath.Join(realParent, "repo.git"), "R-canon", branch, stage.gitDir, stage.c0, nil)
		if err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		bLink := b
		bLink.GitDir = filepath.Join(linkParent, "repo.git")
		bLink.RepositoryInstance, err = Instance(bLink)
		if err != nil {
			t.Fatalf("Instance: %v", err)
		}
		_, err = Open(bLink, false)
		requireCode(t, err, "repository_instance_mismatch")
	})

	t.Run("symlink_and_missing_and_file_git_dir", func(t *testing.T) {
		defer guard(t)
		parent, b := newRepo(t)
		moved := filepath.Join(parent, "moved.git")
		if err := os.Rename(b.GitDir, moved); err != nil {
			t.Fatalf("Rename: %v", err)
		}
		// Missing directory
		_, err := Open(b, false)
		requireCode(t, err, "repository_unavailable")

		// Symlink at git_dir (O_NOFOLLOW)
		if err := os.Symlink(moved, b.GitDir); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		_, err = Open(b, false)
		requireCode(t, err, "repository_unavailable")
		if err := os.Remove(b.GitDir); err != nil {
			t.Fatalf("Remove symlink: %v", err)
		}

		// Regular file at git_dir (O_DIRECTORY)
		if err := os.WriteFile(b.GitDir, []byte("not a dir"), 0o700); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		_, err = Open(b, false)
		requireCode(t, err, "repository_unavailable")
	})

	t.Run("changed_mode", func(t *testing.T) {
		defer guard(t)
		_, b := newRepo(t)
		if err := os.Chmod(b.GitDir, 0o755); err != nil {
			t.Fatalf("Chmod: %v", err)
		}
		defer func() { _ = os.Chmod(b.GitDir, 0o700) }()
		_, err := Open(b, false)
		requireCode(t, err, "repository_instance_mismatch")
	})

	t.Run("changed_config", func(t *testing.T) {
		defer guard(t)
		_, b := newRepo(t)
		cfgPath := filepath.Join(b.GitDir, "config")
		orig, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("ReadFile config: %v", err)
		}
		if err := os.WriteFile(cfgPath, append(orig, []byte("\n# tampered\n")...), 0o644); err != nil {
			t.Fatalf("WriteFile config: %v", err)
		}
		_, err = Open(b, false)
		requireCode(t, err, "repository_configuration_changed")
	})

	t.Run("forbidden_repository_files", func(t *testing.T) {
		defer guard(t)
		_, b := newRepo(t)
		forbidden := []string{
			"commondir",
			"shallow",
			"info/grafts",
			"objects/info/alternates",
			"objects/info/http-alternates",
		}
		for _, rel := range forbidden {
			t.Run(rel, func(t *testing.T) {
				defer guard(t)
				p := filepath.Join(b.GitDir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatalf("MkdirAll: %v", err)
				}
				if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
					t.Fatalf("WriteFile: %v", err)
				}
				_, err := Open(b, false)
				requireCode(t, err, "repository_configuration_changed")

				if err := os.Remove(p); err != nil {
					t.Fatalf("Remove: %v", err)
				}
				l, err := Open(b, false)
				if err != nil {
					t.Fatalf("Open after cleanup: %v", err)
				}
				_ = l.Close()
			})
		}
	})

	t.Run("wrong_format_from_rev_parse", func(t *testing.T) {
		defer guard(t)
		parent := canonicalDir(t)

		// Bare repo using files ref-format instead of reftable.
		filesRepo := filepath.Join(parent, "files.git")
		if err := os.Mkdir(filesRepo, 0o700); err != nil {
			t.Fatalf("Mkdir: %v", err)
		}
		if err := os.Chmod(filesRepo, 0o700); err != nil {
			t.Fatalf("Chmod: %v", err)
		}
		runHostGit(t, filesRepo, nil, "init", "-q", "--bare", "--template=", "--ref-format=files", "--object-format=sha1", ".")
		info, err := os.Stat(filesRepo)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		st := info.Sys().(*syscall.Stat_t)
		fb := Binding{
			V:            1,
			Repository:   "R-files",
			GitDir:       filesRepo,
			Device:       int64(st.Dev),
			Inode:        int64(st.Ino),
			Resource:     branch,
			Algorithm:    "sha1",
			InitialOID:   stage.c0,
			Nonce:        strings.Repeat("a", 64),
			ConfigSHA256: sha256File(t, filepath.Join(filesRepo, "config")),
		}
		fb.RepositoryInstance, err = Instance(fb)
		if err != nil {
			t.Fatalf("Instance: %v", err)
		}
		_, err = Open(fb, false)
		requireCode(t, err, "repository_configuration_changed")

		// Real sha256 bare reftable repo opened with a binding claiming sha1.
		src256 := newStageFixture(t, "sha256")
		b256, err := Initialize(filepath.Join(parent, "repo256.git"), "R-256", branch, src256.gitDir, src256.c0, nil)
		if err != nil {
			t.Fatalf("Initialize sha256: %v", err)
		}
		bWrongAlg := b256
		bWrongAlg.Algorithm = "sha1"
		bWrongAlg.InitialOID = stage.c0
		bWrongAlg.RepositoryInstance, err = Instance(bWrongAlg)
		if err != nil {
			t.Fatalf("Instance wrong alg: %v", err)
		}
		_, err = Open(bWrongAlg, false)
		requireCode(t, err, "repository_configuration_changed")
	})

	t.Run("leftover_reftable_lock", func(t *testing.T) {
		defer guard(t)
		_, b := newRepo(t)
		lockPath := filepath.Join(b.GitDir, "reftable", "tables.list.lock")
		if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
			t.Fatalf("WriteFile lock: %v", err)
		}
		_, err := Open(b, false)
		requireCode(t, err, "native_transaction_unfinished")
		_, err = Open(b, true)
		requireCode(t, err, "native_transaction_unfinished")

		if err := os.Remove(lockPath); err != nil {
			t.Fatalf("Remove lock: %v", err)
		}
		l, err := Open(b, false)
		if err != nil {
			t.Fatalf("Open after lock removal: %v", err)
		}
		_ = l.Close()
	})
}

func TestAC4_ChangedPathsAndReads(t *testing.T) {
	defer guard(t)
	requireGit(t)

	stage := newStageFixture(t, "sha1")
	branch := "refs/heads/purser-demo"
	parent := canonicalDir(t)
	gitDir := filepath.Join(parent, "repo.git")
	candidates := []string{stage.c1, stage.c2, stage.cLeft, stage.cRight2, stage.cMerge, stage.cEmpty, stage.cBadPath}
	b, err := Initialize(gitDir, "R-reads", branch, stage.gitDir, stage.c0, candidates)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	l, err := Open(b, true)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = l.Close() }()

	t.Run("changed_paths_rename_revert_merge_empty", func(t *testing.T) {
		defer guard(t)
		paths, err := l.ChangedPaths(stage.c0, stage.c2)
		if err != nil {
			t.Fatalf("ChangedPaths(c0, c2): %v", err)
		}
		want := []string{"keep.txt", "renamed.txt", "to_rename.txt", "transient.txt"}
		if !slices.Equal(paths, want) {
			t.Fatalf("ChangedPaths(c0, c2) = %v, want %v", paths, want)
		}

		mergePaths, err := l.ChangedPaths(stage.c2, stage.cMerge)
		if err != nil {
			t.Fatalf("ChangedPaths(c2, cMerge): %v", err)
		}
		wantMerge := []string{"left.txt", "right.txt"}
		if !slices.Equal(mergePaths, wantMerge) {
			t.Fatalf("ChangedPaths(c2, cMerge) = %v, want %v", mergePaths, wantMerge)
		}

		emptyPaths, err := l.ChangedPaths(stage.cMerge, stage.cEmpty)
		if err != nil {
			t.Fatalf("ChangedPaths(cMerge, cEmpty): %v", err)
		}
		if len(emptyPaths) != 0 {
			t.Fatalf("ChangedPaths(cMerge, cEmpty) = %v, want empty", emptyPaths)
		}

		samePaths, err := l.ChangedPaths(stage.c0, stage.c0)
		if err != nil {
			t.Fatalf("ChangedPaths(c0, c0): %v", err)
		}
		if len(samePaths) != 0 {
			t.Fatalf("ChangedPaths(c0, c0) = %v, want empty", samePaths)
		}
	})

	t.Run("unrepresentable_git_path", func(t *testing.T) {
		defer guard(t)
		_, err := l.ChangedPaths(stage.c0, stage.cBadPath)
		requireCode(t, err, "unrepresentable_git_path")
	})

	t.Run("ref_and_log_and_errors", func(t *testing.T) {
		defer guard(t)
		oid, ok, err := l.Ref("refs/heads/missing")
		if err != nil || ok || oid != "" {
			t.Fatalf("Ref(missing) = (%q, %v, %v), want (\"\", false, nil)", oid, ok, err)
		}

		if _, _, err := l.Run(nil, []int{0}, "symbolic-ref", "refs/heads/sym", branch); err != nil {
			t.Fatalf("symbolic-ref: %v", err)
		}
		_, _, err = l.Ref("refs/heads/sym")
		requireCode(t, err, "symbolic_git_ref")

		if _, _, err := l.Run(nil, []int{0}, "update-ref", "-m", "step 1", branch, stage.c1, stage.c0); err != nil {
			t.Fatalf("update-ref step 1: %v", err)
		}
		if _, _, err := l.Run(nil, []int{0}, "update-ref", "-m", "step 2", branch, stage.c2, stage.c1); err != nil {
			t.Fatalf("update-ref step 2: %v", err)
		}

		entries, err := l.Log(branch)
		if err != nil {
			t.Fatalf("Log: %v", err)
		}
		wantLog := []LogEntry{
			{OID: stage.c0, Message: "purser.init " + b.RepositoryInstance},
			{OID: stage.c1, Message: "step 1"},
			{OID: stage.c2, Message: "step 2"},
		}
		if !slices.Equal(entries, wantLog) {
			t.Fatalf("Log = %+v, want %+v", entries, wantLog)
		}

		// Non-UTF-8 reflog message gives history_unreadable.
		if _, _, err := l.Run(nil, []int{0}, "update-ref", "--create-reflog", "-m", "bad\xffmsg", "refs/heads/badlog", stage.c0); err != nil {
			t.Fatalf("update-ref badlog: %v", err)
		}
		_, err = l.Log("refs/heads/badlog")
		requireCode(t, err, "history_unreadable")
	})
}

func TestAC5_RunStderrOnSuccessAndEnv(t *testing.T) {
	defer guard(t)
	requireGit(t)

	stage := newStageFixture(t, "sha1")
	branch := "refs/heads/purser-demo"
	b, err := Initialize(filepath.Join(canonicalDir(t), "repo.git"), "R-run", branch, stage.gitDir, stage.c0, nil)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	l, err := Open(b, true)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = l.Close() }()

	t.Run("stderr_on_status_zero", func(t *testing.T) {
		defer guard(t)
		if _, _, err := l.Run(nil, []int{0}, "update-ref", "refs/tags/purser-demo", stage.c0); err != nil {
			t.Fatalf("update-ref tag: %v", err)
		}
		// git rev-parse --verify purser-demo exits 0 with "warning: refname 'purser-demo' is ambiguous." on stderr.
		_, _, err := l.Run(nil, []int{0}, "rev-parse", "--verify", "purser-demo")
		requireCode(t, err, "git_command_failed")
	})

	t.Run("status_filtering", func(t *testing.T) {
		defer guard(t)
		_, _, err := l.Run(nil, []int{0}, "show-ref", "--exists", "refs/heads/missing")
		requireCode(t, err, "git_command_failed")

		_, status, err := l.Run(nil, []int{0, 2}, "show-ref", "--exists", "refs/heads/missing")
		if err != nil || status != 2 {
			t.Fatalf("Run with statuses [0,2] = (status=%d, err=%v), want (2, nil)", status, err)
		}
	})

	t.Run("reference_environment_isolation", func(t *testing.T) {
		defer guard(t)
		t.Setenv("GIT_COMMITTER_NAME", "Untrusted Caller")
		t.Setenv("GIT_COMMITTER_EMAIL", "untrusted@example.invalid")
		t.Setenv("GIT_DIR", "/nonexistent/redirected.git")
		t.Setenv("GIT_CONFIG_PARAMETERS", "'core.bare=false'")

		out, status, err := l.Run(nil, []int{0}, "var", "GIT_COMMITTER_IDENT")
		if err != nil || status != 0 {
			t.Fatalf("git var GIT_COMMITTER_IDENT: status=%d err=%v", status, err)
		}
		wantPrefix := "Purser local broker <broker@purser.invalid>"
		if !strings.HasPrefix(string(out), wantPrefix) {
			t.Fatalf("GIT_COMMITTER_IDENT = %q, want prefix %q", string(out), wantPrefix)
		}
	})
}

func TestAC6_ReplacedPathCannotRedirectOpenLease(t *testing.T) {
	defer guard(t)
	requireGit(t)

	stage := newStageFixture(t, "sha1")
	branch := "refs/heads/purser-demo"
	parent := canonicalDir(t)
	pathA := filepath.Join(parent, "repo-a.git")
	pathB := filepath.Join(parent, "repo-b.git")
	pathMoved := filepath.Join(parent, "repo-a-moved.git")

	bindA, err := Initialize(pathA, "R-a", branch, stage.gitDir, stage.c0, []string{stage.c1})
	if err != nil {
		t.Fatalf("Initialize A: %v", err)
	}
	bindB, err := Initialize(pathB, "R-b", branch, stage.gitDir, stage.c2, nil)
	if err != nil {
		t.Fatalf("Initialize B: %v", err)
	}

	l, err := Open(bindA, true)
	if err != nil {
		t.Fatalf("Open A: %v", err)
	}
	defer func() { _ = l.Close() }()

	// Replace bindA.GitDir on disk with repo B while l is open.
	if err := os.Rename(pathA, pathMoved); err != nil {
		t.Fatalf("Rename A -> moved: %v", err)
	}
	if err := os.Rename(pathB, pathA); err != nil {
		t.Fatalf("Rename B -> A: %v", err)
	}

	oid, ok, err := l.Ref(branch)
	if err != nil || !ok || oid != stage.c0 {
		t.Fatalf("Ref on open lease after path swap = (%q, %v, %v), want (%q, true, nil)", oid, ok, err, stage.c0)
	}
	if err := l.IsCommit(stage.c1); err != nil {
		t.Fatalf("IsCommit(c1) on open lease A failed: %v", err)
	}
	requireCode(t, l.IsCommit(stage.c2), "git_command_failed")

	if _, _, err := l.Run(nil, []int{0}, "update-ref", "-m", "via open fd", branch, stage.c1, stage.c0); err != nil {
		t.Fatalf("update-ref through open lease: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Restore directories to verify which repository actually received the write.
	if err := os.Rename(pathA, pathB); err != nil {
		t.Fatalf("Restore A -> B: %v", err)
	}
	if err := os.Rename(pathMoved, pathA); err != nil {
		t.Fatalf("Restore moved -> A: %v", err)
	}

	la, err := Open(bindA, false)
	if err != nil {
		t.Fatalf("Reopen A: %v", err)
	}
	defer func() { _ = la.Close() }()
	gotA, okA, err := la.Ref(branch)
	if err != nil || !okA || gotA != stage.c1 {
		t.Fatalf("repo A tip = (%q, %v, %v), want (%q, true, nil)", gotA, okA, err, stage.c1)
	}

	lb, err := Open(bindB, false)
	if err != nil {
		t.Fatalf("Reopen B: %v", err)
	}
	defer func() { _ = lb.Close() }()
	gotB, okB, err := lb.Ref(branch)
	if err != nil || !okB || gotB != stage.c2 {
		t.Fatalf("repo B tip = (%q, %v, %v), want (%q, true, nil)", gotB, okB, err, stage.c2)
	}
}
