package main

import "context"

type investigation struct {
	alertName string
	refs      int
	// resolve is the resolve notification waiting for the investigation to end.
	resolve *Alert
	refired bool
}

// beginInvestigation marks a and its siblings as firing and being handled. The
// returned func ends that and applies any resolve that arrived meanwhile.
func (p *Pipeline) beginInvestigation(a Alert) func(context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	all := instances(a)
	for _, one := range all {
		if one.Fingerprint == "" {
			continue
		}
		p.markFiringLocked(one)
		inv := p.investigating[one.Fingerprint]
		if inv == nil {
			inv = &investigation{alertName: one.Name()}
			p.investigating[one.Fingerprint] = inv
		}
		inv.refs++
	}
	return func(ctx context.Context) {
		for _, one := range all {
			p.endInvestigation(ctx, one.Fingerprint)
		}
	}
}

func (p *Pipeline) endInvestigation(ctx context.Context, fingerprint string) {
	p.mu.Lock()
	inv := p.investigating[fingerprint]
	if inv == nil {
		p.mu.Unlock()
		return
	}
	if inv.refs--; inv.refs > 0 {
		p.mu.Unlock()
		return
	}
	resolve := inv.resolve
	inv.resolve, inv.refired = nil, false
	if resolve == nil {
		delete(p.investigating, fingerprint)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()

	_ = p.handleResolved(ctx, *resolve)

	p.mu.Lock()
	refired := inv.refired
	if inv.refs == 0 && inv.resolve == nil {
		delete(p.investigating, fingerprint)
	}
	p.mu.Unlock()
	// A firing that landed while the resolve was being applied found no
	// pending close to cancel.
	if refired {
		p.cancelPendingClose(*resolve)
	}
}

// holdResolve keeps a resolve back while its alert is being investigated: the
// ticket it applies to may not exist or be open until that ends.
func (p *Pipeline) holdResolve(a Alert) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	inv := p.investigating[a.Fingerprint]
	if inv == nil || inv.refs == 0 {
		return false
	}
	inv.resolve = &a
	return true
}

// endedMeanwhile reports whether every instance of a has resolved while being
// investigated.
func (p *Pipeline) endedMeanwhile(a Alert) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, one := range instances(a) {
		inv := p.investigating[one.Fingerprint]
		if inv == nil || inv.resolve == nil {
			return false
		}
	}
	return true
}

// markFiringLocked withdraws a held resolve: the alert has fired since.
func (p *Pipeline) markFiringLocked(a Alert) {
	if p.firedSinceStart != nil && len(p.firedSinceStart) < maxTrackedFirings {
		p.firedSinceStart[a.Fingerprint] = true
	}
	if inv := p.investigating[a.Fingerprint]; inv != nil {
		inv.resolve, inv.refired = nil, true
	}
}

func (p *Pipeline) refired(a Alert) {
	for _, one := range instances(a) {
		p.mu.Lock()
		p.markFiringLocked(one)
		p.mu.Unlock()
		p.cancelPendingClose(one)
	}
}
