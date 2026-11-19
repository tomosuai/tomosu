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
	if err == nil && r.Status != prorules.AnswerCurrent {
		l.store.LogTransfer(Transfer{What: "Pro rules request", Detail: "This engine's public install key and the version of Pro rules it has, so the rules can be encrypted for this engine only."})
	}
	return r, err
}

// ProEntitled says someone is signed in with a Pro plan.
func (l *Link) ProEntitled() bool {
	st := l.Status()
	return st.SignedIn && st.Plan == PlanPro
}

// ProKeys asks Tomosu cloud for the keys that open the rules inside the Pro executable (tomosu-pro), sealed to this
// install's public key (contract: the cloud API notes). It is the only time the Pro executable path touches the cloud;
// a scan never does. It never signs anyone out.
func (l *Link) ProKeys(ctx context.Context, req prorules.Request) (prorules.Response, error) {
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
	err = c.do(ctx, "POST", "/api/v1/rules/keys", se.Token, c.maxAttempts, req, &r)
	if err == nil && r.Status != prorules.AnswerCurrent {
		l.store.LogTransfer(Transfer{What: "Pro rule keys request", Detail: "This engine's public install key and the version of the Pro rules it has, so the keys can be sealed for this engine only. The keys open rules that are kept inside the Pro program on this computer."})
	}
	return r, err
}
