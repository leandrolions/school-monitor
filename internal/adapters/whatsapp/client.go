package whatsapp

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/mdp/qrterminal/v3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"school-monitor/internal/domain"
)

type Client struct {
	client   *whatsmeow.Client
	store    *sqlstore.Container
	failures chan error
}

func Open(ctx context.Context, path string) (*Client, error) {
	store, err := sqlstore.New(ctx, "sqlite3", "file:"+path+"?_foreign_keys=on&_busy_timeout=5000", nil)
	if err != nil {
		return nil, err
	}

	device, err := store.GetFirstDevice(ctx)
	if err != nil {
		store.Close()
		return nil, err
	}
	wa := whatsmeow.NewClient(device, nil)

	connectionErrors := make(chan error, 1)
	wa.AddEventHandler(func(v interface{}) {
		var failure error
		switch event := v.(type) {
		case *events.ClientOutdated:
			failure = fmt.Errorf("WhatsApp recusou a versão do cliente (405)")
		case *events.ConnectFailure:
			failure = fmt.Errorf("WhatsApp recusou a conexão (código %d)", int(event.Reason))
		case *events.LoggedOut:
			failure = fmt.Errorf("sessão WhatsApp desvinculada (código %d)", int(event.Reason))
		case *events.StreamReplaced:
			failure = fmt.Errorf("sessão WhatsApp conectada simultaneamente em outro processo")
		case *events.TemporaryBan:
			failure = fmt.Errorf("WhatsApp informou restrição temporária (código %d)", int(event.Code))
		}
		if failure != nil {
			select {
			case connectionErrors <- failure:
			default:
			}
		}
	})

	return &Client{client: wa, store: store, failures: connectionErrors}, nil
}
func (c *Client) Close() { c.client.Disconnect(); c.store.Close() }
func (c *Client) Listen(ctx context.Context, group string, loc *time.Location, save func(context.Context, domain.Message) error) {
	c.client.AddEventHandler(func(v interface{}) {
		m, ok := v.(*events.Message)
		if !ok || m.Info.Chat.String() != group || m.Info.IsFromMe {
			return
		}
		txt := m.Message.GetConversation()
		if txt == "" {
			txt = m.Message.GetExtendedTextMessage().GetText()
		}
		if txt == "" {
			txt = m.Message.GetImageMessage().GetCaption()
		}
		if txt == "" {
			txt = m.Message.GetDocumentMessage().GetCaption()
		}
		if txt == "" {
			txt = "[Mensagem sem texto: mídia não interpretada nesta versão]"
		}
		if len([]rune(txt)) > 12000 {
			txt = string([]rune(txt)[:12000]) + " [truncada]"
		}
		e := save(ctx, domain.Message{ID: m.Info.ID, At: m.Info.Timestamp.In(loc).Format(time.RFC3339), Sender: m.Info.Sender.String(), Text: txt})
		if e != nil {
			log.Print("erro ao persistir mensagem: ", e)
		}
	})

}
func (c *Client) Connect(ctx context.Context) error {
	if c.client.Store.ID == nil {
		qr, e := c.client.GetQRChannel(ctx)
		if e != nil {
			return e
		}
		if e = c.client.ConnectContext(ctx); e != nil {
			return e
		}
		for item := range qr {
			if item.Event == "code" {
				fmt.Println("WhatsApp > Dispositivos conectados > Conectar dispositivo:")
				qrterminal.GenerateHalfBlock(item.Code, qrterminal.L, os.Stdout)
			} else {
				log.Print("vinculação: ", item.Event)
			}
		}
		if c.client.Store.ID == nil {
			return fmt.Errorf("vinculação não concluída")
		}
	} else {
		if err := c.client.ConnectContext(ctx); err != nil {
			return err
		}
	}

	return nil
}
func (c *Client) Groups(ctx context.Context) ([]*types.GroupInfo, error) {
	return JoinedGroupsWhenReady(ctx, c.client, c.failures)
}

type groupClient interface {
	WaitForConnection(time.Duration) bool
	GetJoinedGroups(context.Context) ([]*types.GroupInfo, error)
}

func JoinedGroupsWhenReady(ctx context.Context, client groupClient, failures ...<-chan error) ([]*types.GroupInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var failure <-chan error
	if len(failures) > 0 {
		failure = failures[0]
	}
	log.Print("Aguardando conexão autenticada do WhatsApp antes de consultar grupos...")
	for {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("WhatsApp não ficou pronto para consultar grupos: %w", err)
		}
		if client.WaitForConnection(time.Second) {
			return client.GetJoinedGroups(ctx)
		}
		// A successful pairing replaces the initial socket. WaitForConnection can
		// return false during that expected disconnect, before autoreconnect runs.
		select {
		case err := <-failure:
			return nil, err
		case <-ctx.Done():
			return nil, fmt.Errorf("WhatsApp não ficou pronto para consultar grupos: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}
