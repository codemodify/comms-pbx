// Command program is an example of a program node's program (design D4):
// it connects to pbxd as any client does, serves a program for a tenant,
// and drives each call offered to it through pbxapi.Control. This one
// answers, plays the prompt its node's "prompt" parameter names, and asks
// for a digit: 1 sends the call to the node's "transfer" number, any other
// returns the call to the graph with the digit as its result (the node's
// results choose where it goes), none with "timeout".
//
//	go run ./examples/program --daemon unix:///run/user/1000/comms-pbx/pbxd.sock --tenant acme --program demo
//
// On pbxd's Unix socket it is the install's provider; over the network,
// sign in first and give --token (an admin of the tenant).
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"

	"github.com/codemodify/comms-pbx/pbxapi"
	client "goframework.io/app-plugin/client"

	_ "goframework.io/app-spec/protocol/transport/websocket"
)

func main() {
	daemon := flag.String("daemon", "", "pbxd's address: its Unix socket, or wss://host:7444/clients")
	token := flag.String("token", os.Getenv("PBX_TOKEN"), "a session's token, over the network")
	tenant := flag.String("tenant", "", "the tenant's slug")
	program := flag.String("program", "demo", "the program its program nodes name")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var control pbxapi.Control
	offers := make(chan pbxapi.CallOffer, 16)
	connection, err := client.Connect(ctx, client.Options{Address: *daemon, Name: "example-program", Version: "1", Token: *token},
		client.OnEvent(pbxapi.OfferedEvent, func(_ context.Context, offer pbxapi.CallOffer) { offers <- offer }),
		client.OnEvent(pbxapi.EndedEvent, func(_ context.Context, ended pbxapi.CallEnded) { log.Printf("call %s: %s", ended.CallID, ended.Why) }))
	if err != nil {
		log.Fatal(err)
	}
	defer connection.Close()
	control = pbxapi.NewControl(connection)
	tenants, err := pbxapi.NewTenants(connection).List(ctx)
	if err != nil {
		log.Fatal(err)
	}
	tenantID := ""
	for _, t := range tenants {
		if t.Slug == *tenant {
			tenantID = t.ID
		}
	}
	if tenantID == "" {
		log.Fatalf("no tenant %q", *tenant)
	}
	if err := control.Serve(ctx, pbxapi.ServeInput{TenantID: tenantID, Program: *program}); err != nil {
		log.Fatal(err)
	}
	log.Printf("serving %q for %s", *program, *tenant)
	for {
		select {
		case <-ctx.Done():
			return
		case offer := <-offers:
			go func() {
				if err := drive(ctx, control, offer); err != nil {
					log.Printf("call %s: %v", offer.CallID, err)
				}
			}()
		}
	}
}

// drive is one call.
func drive(ctx context.Context, control pbxapi.Control, offer pbxapi.CallOffer) error {
	log.Printf("call %s from %s to %s", offer.CallID, offer.From, offer.To)
	if err := control.Answer(ctx, offer.CallID); err != nil {
		return err
	}
	pressed := ""
	if prompt := offer.Params["prompt"]; prompt != "" {
		digit, err := control.Play(ctx, pbxapi.PlayInput{CallID: offer.CallID, PromptID: prompt, Interruptible: true})
		if err != nil {
			return err
		}
		pressed = digit
	}
	if pressed == "" {
		digits, err := control.Collect(ctx, pbxapi.CollectInput{CallID: offer.CallID, Max: 1, TimeoutSeconds: 5})
		if err != nil {
			return err
		}
		pressed = digits
	}
	switch {
	case pressed == "1" && offer.Params["transfer"] != "":
		log.Printf("call %s: 1, to %s", offer.CallID, offer.Params["transfer"])
		return control.Transfer(ctx, pbxapi.TransferInput{CallID: offer.CallID, Number: offer.Params["transfer"]})
	case pressed == "":
		pressed = "timeout"
	}
	log.Printf("call %s: back to the graph with %q", offer.CallID, pressed)
	return control.Return(ctx, pbxapi.ReturnInput{CallID: offer.CallID, Result: pressed})
}

