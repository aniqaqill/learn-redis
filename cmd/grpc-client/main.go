package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	bookingv1 "github.com/aniqaqill/learn-redis/api/booking/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func main() {
	target := flag.String("target", "localhost:9090", "gRPC server address")
	operation := flag.String("operation", "get", "get or create")
	bypass := flag.Bool("bypass-cache", false, "read directly from PostgreSQL")
	idempotencyKey := flag.String("idempotency-key", "grpc-demo-001", "idempotency key for create")
	flag.Parse()

	connection, err := grpc.NewClient(*target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		fail(err)
	}
	defer connection.Close()
	client := bookingv1.NewBookingServiceClient(connection)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var response proto.Message
	switch *operation {
	case "get":
		response, err = client.GetEvent(ctx, &bookingv1.GetEventRequest{EventId: "event-001", BypassCache: *bypass})
	case "create":
		response, err = client.CreateBooking(ctx, &bookingv1.CreateBookingRequest{
			EventId: "event-001", CustomerId: "grpc-learner", Seats: 1, IdempotencyKey: *idempotencyKey,
		})
	default:
		fail(fmt.Errorf("unknown operation %q", *operation))
	}
	if err != nil {
		fail(err)
	}

	data, err := protojson.MarshalOptions{Multiline: true, Indent: "  "}.Marshal(response)
	if err != nil {
		fail(err)
	}
	fmt.Println(string(data))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
