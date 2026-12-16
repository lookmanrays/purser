package model

import (
	"math"
	"math/big"
)

func (u *Usage) accept(r Reply, p Prices) error {
	next := *u
	counts := [...]*int64{&next.InputTokens, &next.CacheWriteTokens, &next.CachedTokens, &next.OutputTokens}
	tokens := [...]int64{r.InputTokens, r.CacheWriteTokens, r.CachedTokens, r.OutputTokens}
	prices := [...]int64{p.Input, p.CacheWrite, p.Cached, p.Output}
	charge := big.NewInt(500000)
	var term, rate big.Int
	if r.Text == "" {
		return &Error{Code: "bad_reply", Detail: "missing reply text"}
	}
	for i, count := range counts {
		if tokens[i] < 0 || tokens[i] > math.MaxInt64-*count {
			return &Error{Code: "bad_reply", Detail: "invalid or unrepresentable token count"}
		}
		*count += tokens[i]
		charge.Add(charge, term.Mul(term.SetInt64(*count), rate.SetInt64(prices[i])))
	}
	charge.Quo(charge, big.NewInt(1000000))
	if !charge.IsInt64() {
		return &Error{Code: "bad_reply", Detail: "unrepresentable usage charge"}
	}
	next.USDMicros = charge.Int64()
	*u = next
	return nil
}
