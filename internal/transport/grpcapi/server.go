package grpcapi

import (
	"context"
	"errors"
	"time"

	bookingv1 "github.com/aniqaqill/learn-redis/api/booking/v1"
	"github.com/aniqaqill/learn-redis/internal/booking"
	"github.com/aniqaqill/learn-redis/internal/observability"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Server struct {
	bookingv1.UnimplementedBookingServiceServer
	service *booking.Service
}

func New(service *booking.Service) *Server {
	return &Server{service: service}
}

func (s *Server) GetEvent(ctx context.Context, req *bookingv1.GetEventRequest) (*bookingv1.GetEventResponse, error) {
	result, err := s.service.GetEvent(ctx, req.GetEventId(), req.GetBypassCache())
	if err != nil {
		return nil, grpcError(err)
	}
	return &bookingv1.GetEventResponse{
		Event: &bookingv1.Event{
			Id: result.Event.ID, Name: result.Event.Name, Capacity: result.Event.Capacity,
			AvailableSeats: result.Event.AvailableSeats,
		},
		Cache: result.Cache,
	}, nil
}

func (s *Server) CreateBooking(ctx context.Context, req *bookingv1.CreateBookingRequest) (*bookingv1.CreateBookingResponse, error) {
	result, err := s.service.CreateBooking(ctx, booking.CreateRequest{
		EventID: req.GetEventId(), CustomerID: req.GetCustomerId(), Seats: req.GetSeats(),
		IdempotencyKey: req.GetIdempotencyKey(),
	}, "grpc")
	if err != nil {
		return nil, grpcError(err)
	}
	return &bookingv1.CreateBookingResponse{Booking: toProto(result.Booking), Replayed: result.Replayed}, nil
}

func UnaryMetrics(metrics *observability.Metrics) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		started := time.Now()
		response, err := handler(ctx, req)
		metrics.ObserveTransport("grpc", info.FullMethod, status.Code(err).String(), time.Since(started))
		return response, err
	}
}

func grpcError(err error) error {
	switch {
	case errors.Is(err, booking.ErrInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, booking.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, booking.ErrSoldOut), errors.Is(err, booking.ErrRequestInProgress), errors.Is(err, booking.ErrIdempotencyReuse):
		return status.Error(codes.Aborted, err.Error())
	default:
		return status.Error(codes.Internal, err.Error())
	}
}

func toProto(value booking.Booking) *bookingv1.Booking {
	return &bookingv1.Booking{
		Id: value.ID, EventId: value.EventID, CustomerId: value.CustomerID,
		Seats: value.Seats, Status: value.Status, CreatedAt: value.CreatedAt.Format(time.RFC3339Nano),
	}
}
