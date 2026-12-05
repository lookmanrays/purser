package work

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/artifacts"
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
	"github.com/lookmanrays/purser/internal/testvectors"
)

var _ gate.ArtifactStore = (*artifacts.Store)(nil)

func guard(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

type parityWitness struct {
	Candidate       map[string]any `json:"candidate"`
	DefinitionUTF8  string         `json:"definition_utf8"`
	EnvironmentUTF8 string         `json:"environment_utf8"`
	ArtifactUTF8    string         `json:"artifact_utf8"`
}

type parityCriterion struct {
	Work            string `json:"work"`
	Observer        string `json:"observer"`
	DefinitionUTF8  string `json:"definition_utf8"`
	EnvironmentUTF8 string `json:"environment_utf8"`
}

type parityBinding struct {
	ActorID     string           `json:"actor_id"`
	Role        string           `json:"role"`
	PrincipalID string           `json:"principal_id"`
	Commitment  *string          `json:"commitment"`
	Assignment  *string          `json:"assignment"`
	Witness     *parityWitness   `json:"witness"`
	Criterion   *parityCriterion `json:"criterion"`
}

type parityReceipt struct {
	ActorID     string         `json:"actor_id"`
	ProposalID  string         `json:"proposal_id"`
	Digest      string         `json:"digest"`
	Disposition string         `json:"disposition"`
	Code        string         `json:"code"`
	Details     map[string]any `json:"details"`
	Revision    int64          `json:"revision"`
}

type parityRecord struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Commitment string         `json:"commitment"`
	Changed    int64          `json:"changed"`
	Fields     map[string]any `json:"fields"`
}

type parityLifecycleStep struct {
	Name            string                  `json:"name"`
	Binding         parityBinding           `json:"binding"`
	Proposal        map[string]any          `json:"proposal"`
	ExpectedReceipt parityReceipt           `json:"expected_receipt"`
	ExpectedRecords map[string]parityRecord `json:"expected_records"`
}

type parityNegativeOp struct {
	Name         string         `json:"name"`
	Binding      parityBinding  `json:"binding"`
	Proposal     map[string]any `json:"proposal"`
	ExpectedCode string         `json:"expected_code"`
}

type parityCandidateCase struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
	Valid bool   `json:"valid"`
}

type parityNegativeEventCase struct {
	Name          string         `json:"name"`
	Type          string         `json:"type"`
	Data          map[string]any `json:"data"`
	ExpectedError string         `json:"expected_error"`
}

type parityNegativeEvents struct {
	BaseProjection map[string]any            `json:"base_projection"`
	Cases          []parityNegativeEventCase `json:"cases"`
}

type workParity struct {
	Comment           string                `json:"_comment"`
	DefinitionUTF8    string                `json:"definition_utf8"`
	EnvironmentUTF8   string                `json:"environment_utf8"`
	ReportUTF8        string                `json:"report_utf8"`
	DefinitionSHA256  string                `json:"definition_sha256"`
	EnvironmentSHA256 string                `json:"environment_sha256"`
	ReportSHA256      string                `json:"report_sha256"`
	LifecycleTrace    []parityLifecycleStep `json:"lifecycle_trace"`
	NegativeOps       []parityNegativeOp    `json:"negative_ops"`
	CandidateCases    []parityCandidateCase `json:"candidate_cases"`
	NegativeEvents    parityNegativeEvents  `json:"negative_events"`
}

func normalizeNumbers(val any) any {
	switch v := val.(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		if f, err := v.Float64(); err == nil {
			return f
		}
		return v.String()
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, child := range v {
			out[k] = normalizeNumbers(child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = normalizeNumbers(child)
		}
		return out
	default:
		return val
	}
}

func readParity(t *testing.T) *workParity {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "work_parity.json"))
	if err != nil {
		t.Fatalf("read testdata/work_parity.json: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var p workParity
	if err := dec.Decode(&p); err != nil {
		t.Fatalf("decode work_parity.json: %v", err)
	}
	for i := range p.LifecycleTrace {
		p.LifecycleTrace[i].Proposal = normalizeNumbers(p.LifecycleTrace[i].Proposal).(map[string]any)
		p.LifecycleTrace[i].ExpectedReceipt.Details = normalizeNumbers(p.LifecycleTrace[i].ExpectedReceipt.Details).(map[string]any)
		for k, rec := range p.LifecycleTrace[i].ExpectedRecords {
			rec.Fields = normalizeNumbers(rec.Fields).(map[string]any)
			p.LifecycleTrace[i].ExpectedRecords[k] = rec
		}
		if p.LifecycleTrace[i].Binding.Witness != nil {
			p.LifecycleTrace[i].Binding.Witness.Candidate = normalizeNumbers(p.LifecycleTrace[i].Binding.Witness.Candidate).(map[string]any)
		}
	}
	for i := range p.NegativeOps {
		p.NegativeOps[i].Proposal = normalizeNumbers(p.NegativeOps[i].Proposal).(map[string]any)
		if p.NegativeOps[i].Binding.Witness != nil {
			p.NegativeOps[i].Binding.Witness.Candidate = normalizeNumbers(p.NegativeOps[i].Binding.Witness.Candidate).(map[string]any)
		}
	}
	for i := range p.CandidateCases {
		p.CandidateCases[i].Value = normalizeNumbers(p.CandidateCases[i].Value)
	}
	p.NegativeEvents.BaseProjection = normalizeNumbers(p.NegativeEvents.BaseProjection).(map[string]any)
	for i := range p.NegativeEvents.Cases {
		p.NegativeEvents.Cases[i].Data = normalizeNumbers(p.NegativeEvents.Cases[i].Data).(map[string]any)
	}
	return &p
}

// setWitness assigns w to b.Witness using reflection so tests compile against P1-03's
// Binding stub and enforce the typed *gate.Witness field once P1-04 updates types.go.
func setWitness(t *testing.T, b *gate.Binding, w *gate.Witness) {
	t.Helper()
	f := reflect.ValueOf(b).Elem().FieldByName("Witness")
	if !f.IsValid() {
		t.Fatal("gate.Binding missing Witness field")
	}
	want := reflect.TypeOf(w)
	if f.Type() != want {
		t.Fatalf("gate.Binding.Witness has type %v, want %v", f.Type(), want)
	}
	f.Set(reflect.ValueOf(w))
}

// setCriterion assigns c to b.Criterion using reflection so tests compile against P1-03's
// Binding and enforce the typed *gate.Criterion field once P1-04 updates types.go.
func setCriterion(t *testing.T, b *gate.Binding, c *gate.Criterion) {
	t.Helper()
	f := reflect.ValueOf(b).Elem().FieldByName("Criterion")
	if !f.IsValid() {
		t.Fatal("gate.Binding missing Criterion field")
	}
	want := reflect.TypeOf(c)
	if f.Type() != want {
		t.Fatalf("gate.Binding.Criterion has type %v, want %v", f.Type(), want)
	}
	f.Set(reflect.ValueOf(c))
}

func (pb parityBinding) toGate(t *testing.T) gate.Binding {
	t.Helper()
	b := gate.Binding{
		ActorID:     pb.ActorID,
		Role:        pb.Role,
		PrincipalID: pb.PrincipalID,
		Commitment:  pb.Commitment,
		Assignment:  pb.Assignment,
	}
	if pb.Witness != nil {
		setWitness(t, &b, &gate.Witness{
			Candidate:   pb.Witness.Candidate,
			Definition:  []byte(pb.Witness.DefinitionUTF8),
			Environment: []byte(pb.Witness.EnvironmentUTF8),
			Artifact:    []byte(pb.Witness.ArtifactUTF8),
		})
	}
	if pb.Criterion != nil {
		setCriterion(t, &b, &gate.Criterion{
			Work:        pb.Criterion.Work,
			Observer:    pb.Criterion.Observer,
			Definition:  []byte(pb.Criterion.DefinitionUTF8),
			Environment: []byte(pb.Criterion.EnvironmentUTF8),
		})
	}
	return b
}

type workTestEnv struct {
	store     *store.Store
	artifacts *artifacts.Store
	artDir    string
	gate      *gate.Gate
	reg       *projection.Registry
	wire      *testvectors.WireVector
	clockTime time.Time
}

func newWorkTestEnv(t *testing.T) *workTestEnv {
	t.Helper()
	tmp := t.TempDir()
	w := testvectors.Wire()
	reg := projection.Base()
	s, err := store.Open(filepath.Join(tmp, "project.db"), store.Options{
		Registry:    reg,
		BusyTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.Initialize(); err != nil {
		t.Fatalf("store.Initialize: %v", err)
	}

	artDir := filepath.Join(tmp, "project.db.artifacts")
	art, err := artifacts.Open(artDir)
	if err != nil {
		t.Fatalf("artifacts.Open: %v", err)
	}

	ts, err := codec.ParseTime(w.ClockByBatch[0])
	if err != nil {
		t.Fatalf("ParseTime: %v", err)
	}
	env := &workTestEnv{
		store:     s,
		artifacts: art,
		artDir:    artDir,
		reg:       reg,
		wire:      w,
		clockTime: ts,
	}
	g := gate.New(gate.Options{
		Store:     s,
		Artifacts: art,
		Clock:     func() time.Time { return env.clockTime },
	})
	if err := gate.RegisterM1(g); err != nil {
		t.Fatalf("gate.RegisterM1: %v", err)
	}
	if err := Register(g, reg); err != nil {
		t.Fatalf("work.Register: %v", err)
	}
	env.gate = g
	return env
}

func (e *workTestEnv) activateCommitment(t *testing.T) int64 {
	t.Helper()
	owner := e.ownerBinding()
	var rev int64
	for i, prop := range e.wire.Proposals {
		ts, err := codec.ParseTime(e.wire.ClockByBatch[i])
		if err != nil {
			t.Fatalf("ParseTime batch %d: %v", i, err)
		}
		e.clockTime = ts
		r := e.admitMust(t, owner, prop)
		rev = r.Revision
	}
	return rev
}

func (e *workTestEnv) ownerBinding() gate.Binding {
	wb := e.wire.Binding
	b := gate.Binding{
		ActorID:     wb["actor_id"].(string),
		Role:        wb["role"].(string),
		PrincipalID: wb["principal_id"].(string),
	}
	if c, ok := wb["commitment"].(string); ok {
		b.Commitment = &c
	}
	if a, ok := wb["assignment"].(string); ok {
		b.Assignment = &a
	}
	return b
}

func (e *workTestEnv) roleBinding(role, actor, commitment string, assignment *string) gate.Binding {
	if actor == "" {
		actor = role + ":test"
	}
	c := commitment
	return gate.Binding{
		ActorID:     actor,
		Role:        role,
		PrincipalID: e.wire.Binding["principal_id"].(string),
		Commitment:  &c,
		Assignment:  assignment,
	}
}

func (e *workTestEnv) encodeProp(t *testing.T, prop map[string]any) []byte {
	t.Helper()
	raw, err := codec.Encode(prop)
	if err != nil {
		t.Fatalf("codec.Encode proposal: %v", err)
	}
	return raw
}

func (e *workTestEnv) admit(t *testing.T, b gate.Binding, prop map[string]any) (projection.Receipt, error) {
	t.Helper()
	return e.gate.Admit(b, e.encodeProp(t, prop))
}

func (e *workTestEnv) admitMust(t *testing.T, b gate.Binding, prop map[string]any) projection.Receipt {
	t.Helper()
	r, err := e.admit(t, b, prop)
	if err != nil {
		t.Fatalf("Admit(%v): %v", prop["proposal_id"], err)
	}
	if r.Disposition != "admitted" && r.Disposition != "pending" {
		t.Fatalf("Admit(%v) = (%s, %s, %v), want admitted/pending", prop["proposal_id"], r.Disposition, r.Code, r.Details)
	}
	return r
}

func (e *workTestEnv) admitOp(t *testing.T, b gate.Binding, commitment, proposalID string, base int64, ops ...map[string]any) (projection.Receipt, error) {
	t.Helper()
	arr := make([]any, len(ops))
	for i, op := range ops {
		arr[i] = op
	}
	prop := map[string]any{
		"v":             int64(1),
		"proposal_id":   proposalID,
		"commitment":    commitment,
		"base_revision": base,
		"ops":           arr,
		"justification": []any{},
	}
	return e.admit(t, b, prop)
}

func (e *workTestEnv) snapshot(t *testing.T) store.Snapshot {
	t.Helper()
	snap, err := e.store.Snapshot(nil)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	return snap
}

func requireErrorCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", want)
	}
	var ce *codec.Error
	if errors.As(err, &ce) && ce.Code == want {
		return
	}
	type coder interface{ Code() string }
	var c coder
	if errors.As(err, &c) && c.Code() == want {
		return
	}
	t.Fatalf("error %v does not have code %q", err, want)
}

func assertReceiptEquals(t *testing.T, got projection.Receipt, want parityReceipt) {
	t.Helper()
	if got.ActorID != want.ActorID || got.ProposalID != want.ProposalID || got.Digest != want.Digest ||
		got.Disposition != want.Disposition || got.Code != want.Code || got.Revision != want.Revision ||
		!reflect.DeepEqual(got.Details, want.Details) {
		t.Errorf("receipt = %+v, want %+v", got, want)
	}
}
