package model

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"
)

// Complete executes a completion and, if necessary, one structured-output repair.
func (g *Gateway) Complete(ctx context.Context, r Request) (resp Response, err error) {
	start := g.opts.Now()
	if ctx.Err() != nil {
		return resp, callError(ctx.Err())
	}
	schema, validation := validateRequest(r)
	if validation != nil {
		return resp, &Error{Code: "bad_request", Detail: validation.Error()}
	}
	spec, ok := g.routes[route{r.Role, r.Tier}]
	if !ok {
		return resp, &Error{Code: "no_model", Detail: string(r.Role) + "/" + string(r.Tier)}
	}
	usage := Usage{Provider: spec.Provider, Model: spec.Name}
	defer func() {
		usage.Latency = g.opts.Now().Sub(start)
		if err != nil {
			failure := callError(err)
			failure.Usage = usage
			err = failure
		} else {
			resp.Usage = usage
		}
	}()
	for attempt := 0; ; attempt++ {
		reply, err := g.call(ctx, spec, r, &usage)
		if err != nil {
			return Response{}, cmp.Or(ctx.Err(), err)
		}
		if err := usage.accept(reply, spec.Prices); err != nil {
			return Response{}, err
		}
		if g.opts.RecordDir != "" {
			if err := writeRecord(g.opts.RecordDir, spec, r, reply); err != nil {
				return Response{}, err
			}
		}
		// Meter and record a successful provider reply even if the caller canceled
		// while the provider was returning it.
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		resp = Response{Text: reply.Text}
		if schema == nil {
			return resp, nil
		}
		resp.JSON, err = validateObject(schema, reply.Text)
		if err == nil {
			return resp, nil
		}
		if attempt == 1 {
			return Response{}, &Error{Code: "schema_violation", Detail: err.Error()}
		}
		r.Messages = append(slices.Clone(r.Messages),
			Message{"assistant", reply.Text},
			Message{"user", "The previous reply did not satisfy the JSON Schema: " + err.Error() + ". Reply with only the corrected JSON object."})
	}
}

func (g *Gateway) call(ctx context.Context, spec Spec, r Request, usage *Usage) (Reply, error) {
	for attempt := 1; ; attempt++ {
		if ctx.Err() != nil {
			return Reply{}, ctx.Err()
		}
		usage.Calls++
		if g.opts.ReplayDir != "" {
			return readRecord(g.opts.ReplayDir, spec, r)
		}
		reply, err := g.providers[spec.Provider].Complete(ctx, spec.Name, r)
		if err == nil {
			return reply, nil
		}
		if canceled := ctx.Err(); canceled != nil {
			return Reply{}, canceled
		}
		var failure *Error
		if attempt == 3 || !errors.As(err, &failure) || (failure.Code != "throttled" && failure.Code != "provider_unavailable") {
			return reply, err
		}
		base := (500 * time.Millisecond) << (attempt - 1)
		delay := time.Duration(float64(base) * (0.5 + g.opts.Jitter()))
		if deadline, ok := ctx.Deadline(); ok && !g.opts.Now().Add(delay).Before(deadline) {
			return Reply{}, err
		}
		if err := g.opts.Sleep(ctx, delay); err != nil {
			return Reply{}, cmp.Or(ctx.Err(), err)
		}
	}
}

func callError(err error) *Error {
	var failure *Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &Error{Code: "deadline_exceeded", Detail: err.Error()}
	case errors.Is(err, context.Canceled):
		return &Error{Code: "canceled", Detail: err.Error()}
	case errors.As(err, &failure):
		return &Error{Code: failure.Code, Detail: failure.Detail}
	default:
		return &Error{Code: "provider_unavailable", Detail: err.Error()}
	}
}
