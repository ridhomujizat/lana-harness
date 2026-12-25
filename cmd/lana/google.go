package main

import (
	lana "github.com/ridhomujizat/lana-harness"
	"github.com/ridhomujizat/lana-harness/internal/googleacct"
	"github.com/ridhomujizat/lana-harness/web"
)

// googleBackend serves the Google section of the Connect page from the runtime (spec 98).
type googleBackend struct {
	*googleacct.Service
	rt *lana.Runtime
}

func (b googleBackend) GoogleAccounts() []web.GoogleAccountView {
	accounts := b.Accounts()
	out := make([]web.GoogleAccountView, 0, len(accounts))
	for _, a := range accounts {
		view := web.GoogleAccountView{
			Alias: a.Alias, Email: a.Email, State: a.State, Approval: a.Approval, Error: a.Error,
			SigningIn: b.SigningIn(a.Alias), LinkedAt: a.LinkedAt, Calendar: a.HasCalendar(), Products: []web.GoogleProductView{},
		}
		for _, p := range b.rt.GoogleServers(a) {
			view.Products = append(view.Products, web.GoogleProductView{
				ID: p.Product, Label: p.Label, Server: p.Server, Granted: p.Granted,
				State: p.State, Tools: p.Tools, Reason: p.Reason,
			})
		}
		out = append(out, view)
	}
	return out
}
