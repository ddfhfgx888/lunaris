package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A separate, opt-in Stripe endpoint. One-off store webhooks never create renewals.
const recurringVersion = "2024-06-20"

var stripeID = regexp.MustCompile("^[a-z]+_[A-Za-z0-9_]+$")

type recurringOffer struct {
	Plan  string `json:"plan"`
	Name  string `json:"name"`
	Price string `json:"price"`
}

func (s *Server) recurringOffers(ctx context.Context) []recurringOffer {
	out := []recurringOffer{}
	if os.Getenv("LUNARIS_STRIPE_RENEWAL_SECRET") == "" || s.billingCfg(ctx).Disabled {
		return out
	}
	for _, v := range strings.Fields(os.Getenv("LUNARIS_STRIPE_RENEWAL_PRICES")) {
		slug, price, _ := strings.Cut(v, "=")
		id, _, name, tier, ok := s.resolvePlanRef(ctx, slug)
		if ok && tier > 0 && stripeID.MatchString(price) && strings.HasPrefix(price, "price_") {
			out = append(out, recurringOffer{id, name, price})
		}
	}
	return out
}
func (s *Server) stripeAPI(ctx context.Context, path string, fields url.Values, key string, out any) error {
	method := "GET"
	if fields != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.stripe.com/v1/"+path, strings.NewReader(fields.Encode()))
	if err != nil {
		return err
	}
	req.SetBasicAuth(os.Getenv("LUNARIS_STRIPE_RENEWAL_KEY"), "")
	req.Header.Set("Stripe-Version", recurringVersion)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	res, err := s.googleHTTP().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return errors.New("payment service unavailable")
	}
	return json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(out)
}
func (s *Server) recurring(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := claimsOf(r).UserID
	w.Header().Set("Cache-Control", "no-store")
	base := officeSite()
	if os.Getenv("LUNARIS_STRIPE_RENEWAL_KEY") == "" || base == "" {
		if r.Method == "GET" {
			writeJSON(w, 200, map[string]bool{"enabled": false})
			return
		}
		w.WriteHeader(503)
		return
	}
	var customer, state string
	var cancel bool
	var until *time.Time
	err := s.DB.QueryRow(ctx, "SELECT customer,status,cancel_at_end,paid_until FROM recurring_accounts WHERE user_id=$1", uid).Scan(&customer, &state, &cancel, &until)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(500)
		return
	}
	offers := s.recurringOffers(ctx)
	if r.Method == "GET" {
		writeJSON(w, 200, map[string]any{"enabled": len(offers) > 0 || customer != "", "offers": offers, "status": state, "portal": customer != "", "cancelAtEnd": cancel, "paidUntil": until})
		return
	}
	if ok, _ := s.limiter.allow("stripe:"+uid, 6); !ok {
		w.WriteHeader(429)
		return
	}
	var in struct {
		Price  string `json:"price"`
		Portal bool   `json:"portal"`
	}
	if !decode(w, r, &in) {
		return
	}
	var result struct{ URL string }
	back := base + "/app/#settings/billing"
	if in.Portal {
		if customer == "" {
			w.WriteHeader(404)
			return
		}
		if s.stripeAPI(ctx, "billing_portal/sessions", url.Values{"customer": {customer}, "return_url": {back}}, "", &result) != nil || !strings.HasPrefix(result.URL, "https://billing.stripe.com/") {
			w.WriteHeader(502)
			return
		}
	} else {
		if !s.riskGate(w, r, "payment", uid, "") {
			return
		}
		var policy protection
		s.loadSetting(ctx, protectionKey, &policy)
		// External currencies cannot be compared to local cents. Fail closed with amount caps.
		if policy.Enabled && !policy.Observe && (policy.MaxOrder > 0 || policy.MaxDaily > 0 || slices.Contains(strings.Fields(policy.BlockedMethods), "stripe")) {
			w.WriteHeader(403)
			return
		}
		var plan string
		for _, o := range offers {
			if o.Price == in.Price {
				plan = o.Plan
				break
			}
		}
		if plan == "" || claimsOf(r).OrgID != "" && s.planGate(ctx, uid, claimsOf(r).OrgID).Team != nil {
			w.WriteHeader(400)
			return
		}
		var existing bool
		if s.DB.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM subscriptions WHERE user_id=$1 AND ends_at>now())", uid).Scan(&existing) != nil || existing {
			w.WriteHeader(409)
			return
		}
		var ref string
		// Reserve the attempt before making a network call. Retry the same session on timeout.
		err = s.DB.QueryRow(ctx, `INSERT INTO recurring_accounts(user_id,ref,plan_id,price) VALUES($1,$2,$3,$4)
 ON CONFLICT(user_id) DO UPDATE SET ref=CASE WHEN recurring_accounts.status='pending' THEN recurring_accounts.ref ELSE excluded.ref END,
 reserved_at=CASE WHEN recurring_accounts.status='pending' THEN recurring_accounts.reserved_at ELSE now() END,status='pending',plan_id=excluded.plan_id,price=excluded.price,external_id=NULL,local_id=NULL,cancel_at_end=false,paid_until=NULL,customer=''
 WHERE recurring_accounts.status IN ('canceled','expired','incomplete_expired') OR (recurring_accounts.status='pending' AND recurring_accounts.price=excluded.price AND recurring_accounts.reserved_at>now()-interval '23 hours')
 RETURNING ref`, uid, officeCode(20), plan, in.Price).Scan(&ref)
		if err != nil {
			w.WriteHeader(409)
			return
		}
		fields := url.Values{"mode": {"subscription"}, "line_items[0][price]": {in.Price}, "line_items[0][quantity]": {"1"}, "subscription_data[metadata][lunaris_ref]": {ref}, "client_reference_id": {ref}, "success_url": {back}, "cancel_url": {back}}
		if s.stripeAPI(ctx, "checkout/sessions", fields, "lunaris-"+ref, &result) != nil || !strings.HasPrefix(result.URL, "https://checkout.stripe.com/") {
			w.WriteHeader(502)
			return
		}
		s.audit(r, "renewal.checkout", "plan", plan, nil)
	}
	writeJSON(w, 200, map[string]string{"url": result.URL})
}

type stripeSubscription struct {
	ID, Customer, Status string
	Metadata             map[string]string
	Cancel               bool `json:"cancel_at_period_end"`
	Items                struct {
		Data []struct {
			Price    struct{ ID string }
			Quantity int
		}
	}
	Latest struct {
		ID, Status, Currency string
		Paid                 int64 `json:"amount_paid"`
		Lines                struct {
			Data []struct {
				Price     *struct{ ID string }
				Period    struct{ Start, End int64 }
				Proration bool
			}
		}
	} `json:"latest_invoice"`
}

func (s *Server) renewalHook(w http.ResponseWriter, r *http.Request) {
	secret := os.Getenv("LUNARIS_STRIPE_RENEWAL_SECRET")
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil || secret == "" || verifyExtSignature("stripe", secret, false, r, raw, time.Now()) != "" {
		w.WriteHeader(403)
		return
	}
	var event struct {
		Type string
		Data struct {
			Object struct {
				ID, Subscription string
				Ref              string `json:"client_reference_id"`
				Parent           struct {
					Details struct{ Subscription string } `json:"subscription_details"`
				} `json:"parent"`
			}
		}
	}
	if json.Unmarshal(raw, &event) != nil {
		w.WriteHeader(400)
		return
	}
	obj := event.Data.Object
	id := obj.Subscription
	switch event.Type {
	case "checkout.session.expired":
		if _, err = s.DB.Exec(r.Context(), "UPDATE recurring_accounts SET status='expired' WHERE ref=$1 AND status='pending'", obj.Ref); err != nil {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
		return
	case "customer.subscription.created", "customer.subscription.updated", "customer.subscription.deleted":
		id = obj.ID
	case "invoice.paid", "invoice.payment_failed", "checkout.session.completed":
		if id == "" {
			id = obj.Parent.Details.Subscription
		}
	default:
		w.WriteHeader(204)
		return
	}
	if !stripeID.MatchString(id) || !strings.HasPrefix(id, "sub_") {
		w.WriteHeader(204)
		return
	}
	// The event only identifies the subscription. Read current state for out-of-order notifications.
	var sub stripeSubscription
	if s.stripeAPI(r.Context(), "subscriptions/"+id+"?expand[]=latest_invoice", nil, "", &sub) != nil || sub.ID != id {
		w.WriteHeader(502)
		return
	}
	if err = s.syncRecurring(r.Context(), sub); err != nil {
		w.WriteHeader(500)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) syncRecurring(ctx context.Context, sub stripeSubscription) error {
	ref := sub.Metadata["lunaris_ref"]
	if ref == "" {
		return nil
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var uid, plan, price, existing, state string
	var local *string
	err = tx.QueryRow(ctx, `SELECT user_id,plan_id,price,coalesce(external_id,''),status,local_id FROM recurring_accounts WHERE ref=$1 FOR UPDATE`, ref).Scan(&uid, &plan, &price, &existing, &state, &local)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if existing != "" && sub.ID != existing || state == "canceled" || state == "expired" {
		return nil
	}
	if len(sub.Items.Data) != 1 || sub.Items.Data[0].Price.ID != price || sub.Items.Data[0].Quantity != 1 || sub.Customer == "" {
		return errors.New("unexpected subscription items")
	}
	_, err = tx.Exec(ctx, "UPDATE recurring_accounts SET external_id=$2,customer=$3,status=$4,cancel_at_end=$5 WHERE ref=$1", ref, sub.ID, sub.Customer, sub.Status, sub.Cancel)
	if err != nil {
		return err
	}
	inv := sub.Latest
	if inv.Status == "paid" && inv.ID != "" && inv.Paid > 0 && sub.Status == "active" {
		for _, line := range inv.Lines.Data {
			if line.Price == nil || line.Price.ID != price || line.Proration || line.Period.End <= time.Now().Unix() || line.Period.Start > time.Now().Unix()+60 {
				continue
			}
			until := time.Unix(line.Period.End, 0)
			tag, err := tx.Exec(ctx, "INSERT INTO recurring_receipts(invoice,user_id,external_id,currency,amount,paid_until) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING", inv.ID, uid, sub.ID, inv.Currency, inv.Paid, until)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				break
			}
			if local == nil {
				var id string
				err = tx.QueryRow(ctx, "INSERT INTO subscriptions(user_id,plan_id,starts_at,ends_at,source) VALUES($1,$2,now(),$3,'stripe') RETURNING id", uid, plan, until).Scan(&id)
				local = &id
			} else {
				_, err = tx.Exec(ctx, "UPDATE subscriptions SET ends_at=greatest(ends_at,$2) WHERE id=$1 AND canceled_at IS NULL", *local, until)
			}
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "UPDATE recurring_accounts SET paid_until=greatest(paid_until,$2),local_id=$3 WHERE ref=$1", ref, until, *local); err != nil {
				return err
			}
			break
		}
	}
	return tx.Commit(ctx)
}
