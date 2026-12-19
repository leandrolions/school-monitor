package whatsapp

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"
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
	mu       sync.RWMutex
	state    string
	observer func(string)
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
	client := &Client{client: wa, store: store, failures: connectionErrors, state: "disconnected"}
	wa.AddEventHandler(func(v interface{}) {
		var failure error
		switch event := v.(type) {
		case *events.Connected:
			client.setState("connected")
		case *events.Disconnected:
			client.setState("disconnected")
		case *events.ClientOutdated:
			failure = fmt.Errorf("WhatsApp rejected the client version (405)")
		case *events.ConnectFailure:
			failure = fmt.Errorf("WhatsApp rejected the connection (code %d)", int(event.Reason))
		case *events.LoggedOut:
			failure = fmt.Errorf("WhatsApp session logged out (code %d)", int(event.Reason))
		case *events.StreamReplaced:
			failure = fmt.Errorf("WhatsApp session is connected in another process")
		case *events.TemporaryBan:
			failure = fmt.Errorf("WhatsApp reported a temporary ban (code %d)", int(event.Code))
		}
		if failure != nil {
			client.setState("disconnected")
			select {
			case connectionErrors <- failure:
			default:
			}
		}
	})

	return client, nil
}
func (c *Client) Observe(observer func(string)) { c.mu.Lock(); c.observer = observer; c.mu.Unlock() }
func (c *Client) setState(state string) {
	c.mu.Lock()
	c.state = state
	observer := c.observer
	c.mu.Unlock()
	if observer != nil {
		observer(state)
	}
}
func (c *Client) State() string { c.mu.RLock(); defer c.mu.RUnlock(); return c.state }
func (c *Client) Close()        { c.client.Disconnect(); c.store.Close() }
func acceptsGroup(chat types.JID, group string, all bool) bool {
	return chat.Server == types.GroupServer && (all || chat.String() == group)
}

func (c *Client) ObserveGroupNames(update func(types.JID, string)) {
	c.client.AddEventHandler(func(v interface{}) {
		switch e := v.(type) {
		case *events.JoinedGroup:
			update(e.JID, e.Name)
		case *events.GroupInfo:
			if e.Name != nil {
				update(e.JID, e.Name.Name)
			}
		}
	})
}

func (c *Client) ListenDynamic(ctx context.Context, group string, settings func(context.Context) (domain.Settings, error), save func(context.Context, domain.Message) error) {
	c.client.AddEventHandler(func(v interface{}) {
		m, ok := v.(*events.Message)
		if !ok || m.Info.IsFromMe || m.Info.Chat.Server != types.GroupServer {
			return
		}
		s, err := settings(ctx)
		if err != nil {
			log.Print("failed to read WhatsApp monitoring settings: ", err)
			return
		}
		if !acceptsGroup(m.Info.Chat, group, s.MonitorAllGroups) {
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
			txt = "[Message without text: media is not interpreted in this version]"
		}
		if len([]rune(txt)) > 12000 {
			txt = string([]rune(txt)[:12000]) + " [truncated]"
		}
		e := save(ctx, domain.Message{GroupJID: m.Info.Chat.String(), ID: m.Info.Chat.String() + "/" + m.Info.ID, At: m.Info.Timestamp.In(s.Location()).Format(time.RFC3339), Sender: m.Info.Sender.String(), Text: txt})
		if e != nil {
			log.Print("failed to persist message: ", e)
		}
	})

}
func (c *Client) Connect(ctx context.Context) error {
	return c.ConnectWithQR(ctx, func(code string, _ time.Duration) {
		if code != "" {
			fmt.Println("WhatsApp > Linked devices > Link a device:")
			qrterminal.GenerateHalfBlock(code, qrterminal.L, os.Stdout)
		}
	})
}
func (c *Client) ConnectWithQR(ctx context.Context, show func(string, time.Duration)) error {
	if c.client.Store.ID == nil {
		defer show("", 0)
		qr, e := c.client.GetQRChannel(ctx)
		if e != nil {
			return e
		}
		if e = c.client.ConnectContext(ctx); e != nil {
			return e
		}
		for item := range qr {
			if item.Event == "code" {
				show(item.Code, item.Timeout)
			} else {
				show("", 0)
				log.Print("pairing: ", item.Event)
			}
		}
		if c.client.Store.ID == nil {
			return fmt.Errorf("WhatsApp pairing did not complete")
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
	log.Print("Waiting for an authenticated WhatsApp connection before querying groups...")
	for {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("WhatsApp was not ready to query groups: %w", err)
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
			return nil, fmt.Errorf("WhatsApp was not ready to query groups: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}
