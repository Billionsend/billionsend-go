package billionsend

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestImportsAMessageAsRawBytes(t *testing.T) {
	c, rec, _ := testClient(t, func(n int, r *http.Request, w http.ResponseWriter) {
		jsonAnswer(w, 201, `{"object":"inbox_import","id":"e1","thread_id":"t1","status":"imported"}`)
	})
	raw := "From: ana@example.com\r\nSubject: Hi\r\n\r\nHello\r\n"
	got, err := c.Inboxes.Messages.Import(context.Background(), "support@acme.dev", []byte(raw), &InboxesMessagesImportParams{
		ReceivedAt: String("2024-05-01T10:00:00Z"),
		ThreadKey:  String("thr-1"),
		Read:       String("true"),
	})
	if err != nil || got.Status != "imported" || got.ThreadID != "t1" {
		t.Fatalf("%+v %v", got, err)
	}
	req := rec.requests[0]
	if req.Method != "POST" || req.URL.Path != "/inboxes/support@acme.dev/messages/import" {
		t.Fatalf("%s %s", req.Method, req.URL.Path)
	}
	q := req.URL.Query()
	if q.Get("received_at") != "2024-05-01T10:00:00Z" || q.Get("thread_key") != "thr-1" || q.Get("read") != "true" {
		t.Fatalf("query %v", q)
	}
	if req.Header.Get("Content-Type") != "message/rfc822" || rec.bodies[0] != raw {
		t.Fatalf("content type %q body %q", req.Header.Get("Content-Type"), rec.bodies[0])
	}
}

func TestAnImportIsNotRepeatedAfterAServerError(t *testing.T) {
	c, rec, _ := testClient(t, func(n int, r *http.Request, w http.ResponseWriter) {
		jsonAnswer(w, 500, `{"name":"internal_server_error","message":"boom","statusCode":500}`)
	})
	if _, err := c.Inboxes.Messages.Import(context.Background(), "i1", []byte("x"), nil); err == nil {
		t.Fatal("want an error")
	}
	if len(rec.requests) != 1 {
		t.Fatalf("%d requests", len(rec.requests))
	}
}

func TestInvoicesListAllWalksForwardOnly(t *testing.T) {
	c, rec, _ := testClient(t, func(n int, r *http.Request, w http.ResponseWriter) {
		if r.URL.Query().Get("after") == "" {
			jsonAnswer(w, 200, `{"object":"list","has_more":true,"data":[{"id":"in_2"}]}`)
			return
		}
		jsonAnswer(w, 200, `{"object":"list","has_more":false,"data":[{"id":"in_1"}]}`)
	})
	var ids []string
	for inv, err := range c.Billing.Invoices.ListAll(context.Background(), &BillingInvoicesListParams{Limit: Int64(1)}) {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, inv.ID)
	}
	if strings.Join(ids, ",") != "in_2,in_1" || rec.requests[1].URL.Path != "/billing/invoices" || rec.requests[1].URL.Query().Get("after") != "in_2" {
		t.Fatalf("%v %v", ids, rec.requests[1].URL)
	}
}

func TestUpdatesAnInboxSignatureAndDeactivationTime(t *testing.T) {
	c, rec, _ := testClient(t, func(n int, r *http.Request, w http.ResponseWriter) {
		jsonAnswer(w, 200, `{"id":"i1"}`)
	})
	_, err := c.Inboxes.Update(context.Background(), "i1", &UpdateInboxRequest{
		Signature:    Value("Ana, Acme"),
		DeactivateAt: Null[string](),
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.bodies[0] != `{"deactivate_at":null,"signature":"Ana, Acme"}` {
		t.Fatalf("body %s", rec.bodies[0])
	}
}

func TestPausesAndResumesABroadcast(t *testing.T) {
	c, rec, _ := testClient(t, func(n int, r *http.Request, w http.ResponseWriter) {
		jsonAnswer(w, 200, `{"id":"b1"}`)
	})
	ctx := context.Background()
	if _, err := c.Broadcasts.Pause(ctx, "b1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Broadcasts.Resume(ctx, "b1"); err != nil {
		t.Fatal(err)
	}
	if rec.requests[0].URL.Path != "/broadcasts/b1/pause" || rec.requests[1].URL.Path != "/broadcasts/b1/resume" {
		t.Fatalf("%s %s", rec.requests[0].URL.Path, rec.requests[1].URL.Path)
	}
}

func TestDomainVerifyAndForgeTakeAnOptionalBody(t *testing.T) {
	c, rec, _ := testClient(t, func(n int, r *http.Request, w http.ResponseWriter) {
		jsonAnswer(w, 200, `{"id":"d1"}`)
	})
	ctx := context.Background()
	if _, err := c.Domains.Verify(ctx, "d1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Domains.Verify(ctx, "d1", &VerifyDomainRequest{Scope: []string{"forge"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Domains.Forge.Enable(ctx, "d1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Domains.Forge.Enable(ctx, "d1", &EnableForgeRequest{CustomReturnPath: String("bounces")}); err != nil {
		t.Fatal(err)
	}
	want := []struct{ path, body string }{
		{"/domains/d1/verify", ""},
		{"/domains/d1/verify", `{"scope":["forge"]}`},
		{"/domains/d1/forge", ""},
		{"/domains/d1/forge", `{"custom_return_path":"bounces"}`},
	}
	for i, w := range want {
		if rec.requests[i].Method != "POST" || rec.requests[i].URL.Path != w.path || rec.bodies[i] != w.body {
			t.Fatalf("request %d: %s %s %q", i, rec.requests[i].Method, rec.requests[i].URL.Path, rec.bodies[i])
		}
	}
	if rec.requests[0].Header.Get("Content-Type") != "" {
		t.Fatalf("content type %q on an empty body", rec.requests[0].Header.Get("Content-Type"))
	}
}

func TestAWalletTopupSendsNoKeyAndHandsOverTheChallenge(t *testing.T) {
	c, rec, _ := testClient(t, func(n int, r *http.Request, w http.ResponseWriter) {
		if r.Header.Get("PAYMENT-SIGNATURE") == "" {
			w.Header().Set("PAYMENT-REQUIRED", "challenge")
			jsonAnswer(w, 402, `{"name":"payment_required","message":"Pay","statusCode":402}`)
			return
		}
		jsonAnswer(w, 200, `{"object":"agent_wallet_topup","status":"credited","api_key":"bs_new"}`)
	})
	var headers http.Header
	_, err := c.Agent.Wallet.Topup(context.Background(), &AgentWalletTopupRequest{Amount: 5}, WithResponseHeaders(&headers))
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 402 || headers.Get("PAYMENT-REQUIRED") != "challenge" {
		t.Fatalf("%v %v", err, headers)
	}
	paid, err := c.Agent.Wallet.Topup(context.Background(), &AgentWalletTopupRequest{Amount: 5}, WithRequestHeader("PAYMENT-SIGNATURE", "signed"))
	if err != nil || paid.APIKey == nil || *paid.APIKey != "bs_new" {
		t.Fatalf("%+v %v", paid, err)
	}
	for _, req := range rec.requests {
		if req.Header.Get("Authorization") != "" {
			t.Fatalf("authorization %q", req.Header.Get("Authorization"))
		}
	}
}

func TestCalendarWritesSendIfMatch(t *testing.T) {
	c, rec, _ := testClient(t, func(n int, r *http.Request, w http.ResponseWriter) {
		jsonAnswer(w, 200, `{"event_id":"e1"}`)
	})
	_, err := c.Inboxes.Calendar.UpdateEvent(context.Background(), "support@acme.dev", "e1", &UpdateCalendarEventRequest{Title: String("Moved")}, &InboxesCalendarUpdateEventParams{IfMatch: String(`"v3"`)})
	if err != nil {
		t.Fatal(err)
	}
	req := rec.requests[0]
	if req.Method != "PATCH" || req.URL.Path != "/inboxes/support@acme.dev/calendar/events/e1" || req.Header.Get("If-Match") != `"v3"` {
		t.Fatalf("%s %s %q", req.Method, req.URL.Path, req.Header.Get("If-Match"))
	}
}

func TestPodsListAllWalksForward(t *testing.T) {
	c, rec, _ := testClient(t, func(n int, r *http.Request, w http.ResponseWriter) {
		if r.URL.Query().Get("after") == "" {
			jsonAnswer(w, 200, `{"object":"list","has_more":true,"data":[{"id":"p2"}]}`)
			return
		}
		jsonAnswer(w, 200, `{"object":"list","has_more":false,"data":[{"id":"p1"}]}`)
	})
	var ids []string
	for pod, err := range c.Pods.ListAll(context.Background(), &PodsListParams{ClientID: String("customer-7")}) {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, pod.ID)
	}
	if strings.Join(ids, ",") != "p2,p1" || rec.requests[0].URL.Query().Get("client_id") != "customer-7" || rec.requests[1].URL.Query().Get("after") != "p2" {
		t.Fatalf("%v %v", ids, rec.requests[1].URL)
	}
}
