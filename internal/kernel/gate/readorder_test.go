package gate_test

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/ops/work"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
	"github.com/lookmanrays/purser/internal/testvectors"
)

const (
	readOrderBase         = 8
	readOrderChild        = "W1"
	readOrderChildChanged = 9
	readOrderHead         = 10
)

func guardReadOrder(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

type readOrderFixture struct {
	gate       *gate.Gate
	binding    gate.Binding
	commitment string
	root       string
}

func newReadOrderFixture(t *testing.T) readOrderFixture {
	t.Helper()
	wire := testvectors.Wire()
	reg := projection.Base()
	s, err := store.Open(filepath.Join(t.TempDir(), "journal.db"), store.Options{Registry: reg})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	if _, err := s.Initialize(); err != nil {
		t.Fatalf("initialize store: %v", err)
	}

	var at time.Time
	g := gate.New(gate.Options{Store: s, Clock: func() time.Time { return at }})
	if err := gate.RegisterM1(g); err != nil {
		t.Fatalf("register M1 operators: %v", err)
	}
	if err := work.Register(g, reg); err != nil {
		t.Fatalf("register work operators: %v", err)
	}
	f := readOrderFixture{
		gate: g,
		binding: gate.Binding{
			ActorID:     wire.Binding["actor_id"].(string),
			Role:        wire.Binding["role"].(string),
			PrincipalID: wire.Binding["principal_id"].(string),
		},
		commitment: wire.Proposals[0]["commitment"].(string),
		root:       wire.Proposals[0]["ops"].([]any)[0].(map[string]any)["root"].(string),
	}
	for i, proposal := range wire.Proposals[:3] {
		at, err = codec.ParseTime(wire.ClockByBatch[i])
		if err != nil {
			t.Fatalf("parse clock for wire proposal %d: %v", i, err)
		}
		receipt := f.admit(t, proposal)
		want := wire.Expected.AdmissionReplies[i]["stdout"].(map[string]any)["receipt"].(map[string]any)
		if receipt.Code != want["code"] || receipt.Disposition != want["disposition"] || receipt.Revision != want["revision"] {
			t.Fatalf("wire proposal %d receipt = %+v, want %v", i, receipt, want)
		}
	}
	receipt := f.propose(t, "p-read-order-child", readOrderBase, map[string]any{
		"op": work.OpWorkCreate, "id": readOrderChild, "parent": f.root, "title": "Child",
	})
	if receipt.Disposition != "admitted" || receipt.Code != "ok" || receipt.Revision != readOrderHead {
		t.Fatalf("child creation receipt = %+v, want admitted/ok at revision %d", receipt, readOrderHead)
	}
	head, err := s.Snapshot(nil)
	if err != nil {
		t.Fatalf("read head: %v", err)
	}
	child, ok := head.Projection.Record(readOrderChild)
	if !ok || child.Changed != readOrderChildChanged {
		t.Fatalf("child at head = %+v, want %s changed at %d", child, readOrderChild, readOrderChildChanged)
	}
	return f
}

func (f readOrderFixture) admit(t *testing.T, proposal map[string]any) projection.Receipt {
	t.Helper()
	raw, err := codec.Encode(proposal)
	if err != nil {
		t.Fatalf("encode proposal: %v", err)
	}
	receipt, err := f.gate.Admit(f.binding, raw)
	if err != nil {
		t.Fatalf("admit proposal %s: %v", proposal["proposal_id"], err)
	}
	return receipt
}

func (f readOrderFixture) propose(t *testing.T, id string, base int64, ops ...any) projection.Receipt {
	t.Helper()
	return f.admit(t, map[string]any{
		"v": int64(1), "proposal_id": id, "commitment": f.commitment,
		"base_revision": base, "ops": ops, "justification": []any{},
	})
}

type readOrderOperator struct {
	name      string
	read      string
	rejection *gate.Rejection
}

func (op readOrderOperator) Name() string { return op.name }

func (op readOrderOperator) Apply(_ gate.Tentative, _ map[string]any, reads *gate.ReadSet) (gate.Outcome, error) {
	if op.read != "" {
		reads.Record(op.read)
	}
	return gate.Outcome{Rejection: op.rejection}, nil
}

func registerReadOrderOp(t *testing.T, g *gate.Gate, op readOrderOperator) map[string]any {
	t.Helper()
	if err := g.Register(op); err != nil {
		t.Fatalf("register %s: %v", op.name, err)
	}
	return map[string]any{"op": op.name}
}

func readOrderConflict() map[string]any {
	return map[string]any{"conflicts": []any{
		map[string]any{"key": readOrderChild, "changed": int64(readOrderChildChanged)},
	}}
}

func wantReadOrderRejection(t *testing.T, receipt projection.Receipt, code string, details map[string]any) {
	t.Helper()
	if receipt.Disposition != "rejected" || receipt.Code != code || !reflect.DeepEqual(receipt.Details, details) {
		t.Errorf("receipt = %s/%s %v, want rejected/%s %v", receipt.Disposition, receipt.Code, receipt.Details, code, details)
	}
}

func TestAC1_ReadThenRejectUsesConflicts(t *testing.T) {
	defer guardReadOrder(t)

	for _, tt := range []struct {
		name        string
		code        string
		earlierRead bool
		laterRead   bool
	}{
		{name: "invalid_op", code: "invalid_op"},
		{name: "forbidden", code: "forbidden"},
		{name: "same_read_in_earlier_op", code: "invalid_op", earlierRead: true},
		{name: "conflict_in_later_op", code: "invalid_op", laterRead: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer guardReadOrder(t)
			f := newReadOrderFixture(t)
			var ops []any
			if tt.earlierRead {
				ops = append(ops, registerReadOrderOp(t, f.gate, readOrderOperator{
					name: "test.read-order-earlier", read: readOrderChild,
				}))
			}
			read := readOrderChild
			if tt.laterRead {
				read = f.root
			}
			ops = append(ops, registerReadOrderOp(t, f.gate, readOrderOperator{
				name: "test.read-order-lifecycle", read: read, rejection: &gate.Rejection{Code: tt.code},
			}))
			if tt.laterRead {
				ops = append(ops, registerReadOrderOp(t, f.gate, readOrderOperator{
					name: "test.read-order-later", read: readOrderChild,
				}))
			}
			receipt := f.propose(t, "p-read-order-lifecycle", readOrderBase, ops...)
			wantReadOrderRejection(t, receipt, "stale_base", readOrderConflict())
		})
	}
}

func TestAC2_ReadlessRejectPreservesCodeAndDetails(t *testing.T) {
	defer guardReadOrder(t)
	f := newReadOrderFixture(t)
	reader := registerReadOrderOp(t, f.gate, readOrderOperator{
		name: "test.read-order-reader", read: readOrderChild,
	})
	rejecter := registerReadOrderOp(t, f.gate, readOrderOperator{
		name: "test.read-order-syntax",
		rejection: &gate.Rejection{
			Code: "invalid_op", Details: map[string]any{"field": "probe-field"},
		},
	})
	control := f.propose(t, "p-read-order-reader", readOrderBase, reader)
	wantReadOrderRejection(t, control, "stale_base", readOrderConflict())

	receipt := f.propose(t, "p-read-order-syntax", readOrderBase, reader, rejecter)
	wantReadOrderRejection(t, receipt, "invalid_op", map[string]any{"field": "probe-field"})
}

func TestAC3_WorkCoverageReadOrder(t *testing.T) {
	defer guardReadOrder(t)

	// Reference parity: run purser.kernel.gate.admit on a fresh Python Store,
	// replay the first three wire-v1 proposals, then submit work.create for W1
	// and each case independently. The receipt is the only event at revision 11.
	for _, tt := range []struct {
		name    string
		base    int64
		k       int64
		code    string
		details map[string]any
	}{
		{name: "stale_base", base: readOrderBase, k: 2, code: "stale_base", details: readOrderConflict()},
		{name: "head", base: readOrderHead, k: 2, code: "invalid_op", details: map[string]any{}},
		{name: "stale_base_valid_k", base: readOrderBase, k: 1, code: "stale_base", details: readOrderConflict()},
		{name: "stale_base_malformed_k", base: readOrderBase, k: 0, code: "invalid_op", details: map[string]any{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer guardReadOrder(t)
			f := newReadOrderFixture(t)
			receipt := f.propose(t, "p-read-order-coverage", tt.base, map[string]any{
				"op": work.OpWorkCoverage, "id": f.root, "kind": "k_of_n", "k": tt.k,
			})
			wantReadOrderRejection(t, receipt, tt.code, tt.details)
			if receipt.Revision != readOrderHead+1 {
				t.Errorf("receipt revision = %d, want %d", receipt.Revision, readOrderHead+1)
			}
		})
	}
}

func TestAC4_EarlierGateTestsStillPass(t *testing.T) {
	defer guardReadOrder(t)

	// The P1-08g baseline already runs the P1-03 and P1-04a gate tests.
	t.Run("ExistingGateTests", gate.TestAC8_ExistingGateTestsStillPass)
	t.Run("GitProofsAndRoles", gate.TestAC1_GitProofsAndRoles)
	t.Run("AttachmentsUnauthenticated", gate.TestAC2_AttachmentsUnauthenticated)
	t.Run("HoldExpiryAndReadVersions", gate.TestAC3_HoldExpiryAndReadVersions)
	t.Run("ApproverResolveAndReject", gate.TestAC4_ApproverResolveAndReject)
	t.Run("RedeliveryLookup", gate.TestAC5_RedeliveryLookup)
	t.Run("AuthorizeAttemptCutoff", gate.TestAC6_AuthorizeAttemptCutoff)
	t.Run("ValidBranchAndGitPaths", gate.TestAC7_ValidBranchAndGitPaths)
}
