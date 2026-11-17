package cloudclient

import (
	"context"
	"time"

	"github.com/tomosuai/tomosu/engine/prorules"
)

// ProRules asks Tomosu cloud for the Pro rules of the signed-in account,
// encrypted to this install's public key (contract: the cloud API notes).
// It never signs anyone out: a refusal here only means no Pro rules.
func (l *Link) ProRules(ctx context.Context, req prorules.Request) (prorules.Response, error) {
	se := l.session()
	if se == nil {
		return prorules.Response{Status: prorules.AnswerNotEntitled}, nil
	}
	c, err := l.client()
	if err != nil {
		return prorules.Response{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*l.cfg.Timeout+10*time.Second)
	defer cancel()
	var r prorules.Response
	err = c.do(ctx, "POST", "/api/v1/rules/pro", se.Token, c.maxAttempts, req, &r)
	return r, err
}

// ProEntitled says someone is signed in with a Pro plan.
func (l *Link) ProEntitled() bool {
	st := l.Status()
	return st.SignedIn && st.Plan == PlanPro
}
