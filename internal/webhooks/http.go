package webhooks

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the webhook endpoints. Every one checks webhooks.manage.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix
	tag := []string{"Webhooks"}

	list := httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/webhooks", "listWebhooks", "List the webhooks of a base")
	list.Tags = tag
	httpx.Register(srv, list, auth.Protected(s.list))

	create := httpx.ProtectedOperation(http.MethodPost, p+"/bases/{baseId}/webhooks", "createWebhook",
		"Create a webhook. Its signing secret is shown only in this answer")
	create.DefaultStatus = http.StatusCreated
	create.Tags = tag
	httpx.Register(srv, create, auth.Protected(s.create))

	get := httpx.ProtectedOperation(http.MethodGet, p+"/webhooks/{webhookId}", "getWebhook", "Get a webhook")
	get.Tags = tag
	httpx.Register(srv, get, auth.Protected(s.get))

	update := httpx.ProtectedOperation(http.MethodPatch, p+"/webhooks/{webhookId}", "updateWebhook",
		"Change a webhook. The caller becomes the member whose access its payloads follow")
	update.Tags = tag
	httpx.Register(srv, update, auth.Protected(s.update))

	remove := httpx.ProtectedOperation(http.MethodDelete, p+"/webhooks/{webhookId}", "deleteWebhook",
		"Delete a webhook and its delivery log")
	remove.DefaultStatus = http.StatusNoContent
	remove.Tags = tag
	httpx.Register(srv, remove, auth.Protected(s.remove))

	rotate := httpx.ProtectedOperation(http.MethodPost, p+"/webhooks/{webhookId}/rotate-secret", "rotateWebhookSecret",
		"Replace a webhook's signing secret. The new one is shown only in this answer")
	rotate.Tags = tag
	httpx.Register(srv, rotate, auth.Protected(s.rotate))

	deliveries := httpx.ProtectedOperation(http.MethodGet, p+"/webhooks/{webhookId}/deliveries", "listWebhookDeliveries",
		"List a webhook's deliveries, newest first")
	deliveries.Tags = tag
	httpx.Register(srv, deliveries, auth.Protected(s.deliveries))

	one := httpx.ProtectedOperation(http.MethodGet, p+"/webhooks/{webhookId}/deliveries/{deliveryId}", "getWebhookDelivery",
		"Get a delivery with its body and attempts")
	one.Tags = tag
	httpx.Register(srv, one, auth.Protected(s.delivery))

	redeliver := httpx.ProtectedOperation(http.MethodPost, p+"/webhooks/{webhookId}/deliveries/{deliveryId}/redeliver",
		"redeliverWebhookDelivery", "Send a finished delivery once more")
	redeliver.DefaultStatus = http.StatusAccepted
	redeliver.Tags = tag
	httpx.Register(srv, redeliver, auth.Protected(s.redeliver))
}

type baseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type webhooksOutput struct {
	Body []api.Webhook
}

func (s *Service) list(ctx context.Context, input *baseInput, actor auth.Actor) (*webhooksOutput, error) {
	out, err := s.List(ctx, actor, input.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &webhooksOutput{Body: out}, nil
}

type createInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   api.WebhookCreate
}

type secretOutput struct {
	Body api.WebhookSecret
}

func (s *Service) create(ctx context.Context, input *createInput, actor auth.Actor) (*secretOutput, error) {
	out, err := s.Create(ctx, actor, input.BaseID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &secretOutput{Body: out}, nil
}

type webhookInput struct {
	WebhookID uuid.UUID `path:"webhookId"`
}

type webhookOutput struct {
	Body api.Webhook
}

func (s *Service) get(ctx context.Context, input *webhookInput, actor auth.Actor) (*webhookOutput, error) {
	out, err := s.Get(ctx, actor, input.WebhookID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &webhookOutput{Body: out}, nil
}

type updateInput struct {
	WebhookID uuid.UUID `path:"webhookId"`
	Body      api.WebhookUpdate
}

func (s *Service) update(ctx context.Context, input *updateInput, actor auth.Actor) (*webhookOutput, error) {
	out, err := s.Update(ctx, actor, input.WebhookID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &webhookOutput{Body: out}, nil
}

func (s *Service) remove(ctx context.Context, input *webhookInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.Delete(ctx, actor, input.WebhookID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

func (s *Service) rotate(ctx context.Context, input *webhookInput, actor auth.Actor) (*secretOutput, error) {
	out, err := s.RotateSecret(ctx, actor, input.WebhookID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &secretOutput{Body: out}, nil
}

type deliveriesInput struct {
	WebhookID uuid.UUID `path:"webhookId"`
	Before    string    `query:"before" maxLength:"200" doc:"The next value of the previous page."`
}

type deliveriesOutput struct {
	Body api.WebhookDeliveryPage
}

func (s *Service) deliveries(ctx context.Context, input *deliveriesInput, actor auth.Actor) (*deliveriesOutput, error) {
	out, err := s.Deliveries(ctx, actor, input.WebhookID, input.Before)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &deliveriesOutput{Body: out}, nil
}

type deliveryInput struct {
	WebhookID  uuid.UUID `path:"webhookId"`
	DeliveryID uuid.UUID `path:"deliveryId"`
}

type deliveryOutput struct {
	Body api.WebhookDeliveryDetail
}

func (s *Service) delivery(ctx context.Context, input *deliveryInput, actor auth.Actor) (*deliveryOutput, error) {
	out, err := s.Delivery(ctx, actor, input.WebhookID, input.DeliveryID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &deliveryOutput{Body: out}, nil
}

type redeliverOutput struct {
	Body api.WebhookDelivery
}

func (s *Service) redeliver(ctx context.Context, input *deliveryInput, actor auth.Actor) (*redeliverOutput, error) {
	out, err := s.Redeliver(ctx, actor, input.WebhookID, input.DeliveryID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &redeliverOutput{Body: out}, nil
}
