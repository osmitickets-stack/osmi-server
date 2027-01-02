// osmi/osmi-server/cmd/main.go
package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/joho/godotenv"
	pb "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	apigrpc "github.com/osmitickets-stack/osmi-server/internal/api/grpc"
	handlersgrpc "github.com/osmitickets-stack/osmi-server/internal/application/handlers/grpc"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"github.com/osmitickets-stack/osmi-server/internal/config"
	"github.com/osmitickets-stack/osmi-server/internal/database"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/cache"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/email"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/payment"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
	"google.golang.org/grpc"
)

func main() {
	log.Println("🚀 OSMI Server - ARQUITECTURA COMPLETA")
	log.Println("=======================================")

	_ = godotenv.Load()
	cfg := config.Load()
	grpcServer, err := apigrpc.NewSecureServer(cfg)
	if err != nil {
		log.Fatalf("gRPC security configuration: %T", err)
	}
	defer grpcServer.Stop()

	if err := database.Init(); err != nil {
		log.Fatalf("❌ Failed to initialize database pool: %T", err)
	}
	defer database.Close()

	// ================================================
	// REPOSITORIOS
	// ================================================

	customerRepo := postgres.NewCustomerRepository(database.Pool)
	eventRepo := postgres.NewEventRepository(database.Pool)
	userRepo := postgres.NewUserRepository(database.Pool)
	categoryRepo := postgres.NewCategoryRepository(database.Pool)
	ticketRepo := postgres.NewTicketRepository(database.Pool)
	ticketTypeRepo := postgres.NewTicketTypeRepository(database.Pool)
	organizerRepo := postgres.NewOrganizerRepository(database.Pool)
	eventStaffRepo := postgres.NewEventStaffRepository(
		database.Pool,
	)
	venueRepo := postgres.NewVenueRepository(database.Pool)
	orderRepo := postgres.NewOrderRepository(database.Pool)
	paymentRepo := postgres.NewPaymentRepository(database.Pool)

	// ================================================
	// SERVICIOS DE SEGURIDAD
	// ================================================

	hasher := security.NewPasswordHasher()

	if cfg.JWT.SecretKey == "" {
		log.Fatal("❌ JWT_SECRET_KEY is required in .env file")
	}

	jwtService := security.NewJWTService(cfg.JWT.SecretKey)

	ticketCredentialService, err := security.NewTicketCredentialService(
		cfg.TicketQR.ActiveKeyID,
		[]byte(cfg.TicketQR.SigningKey),
	)
	if err != nil {
		log.Fatalf("❌ invalid ticket QR configuration: %T", err)
	}

	// ================================================
	// SERVICIOS
	// ================================================

	// Crear cliente Redis
	redisClient, err := cache.NewRedisClient(cfg.Redis.URL, cfg.Redis.Password, cfg.Redis.DB)
	if err != nil {
		log.Printf("⚠️ Redis not available: %T", err)
	} else {
		log.Println("✅ Redis connected")
	}

	customerService := services.NewCustomerService(customerRepo)
	ticketService := services.NewTicketService(
		ticketRepo,
		ticketTypeRepo,
		eventRepo,
		customerRepo,
		nil,
		ticketCredentialService,
	)
	checkInAuthorizationService := services.NewCheckInAuthorizationService(
		userRepo,
		eventRepo,
		organizerRepo,
		eventStaffRepo,
	)

	ticketService.SetCheckInAuthorization(
		checkInAuthorizationService,
	)
	ticketTypeService := services.NewTicketTypeService(ticketTypeRepo, eventRepo)
	eventService := services.NewEventService(
		eventRepo,
		organizerRepo,
		venueRepo,
		categoryRepo,
		ticketTypeRepo,
	)
	userService := services.NewUserService(
		userRepo,
		userRepo,
		nil,
		hasher,
		jwtService,
		redisClient,
	)
	categoryService := services.NewCategoryService(categoryRepo, eventRepo)
	orderService := services.NewOrderService(
		orderRepo,
		customerRepo,
		ticketTypeRepo,
		ticketRepo,
		ticketCredentialService,
	)

	// Servicio de pagos con Stripe
	stripeClient := payment.NewStripeClient(cfg.Stripe.SecretKey)
	paymentService := services.NewPaymentService(
		paymentRepo,
		orderRepo,
		ticketRepo,
		ticketTypeRepo,
		eventRepo,
		stripeClient,
		cfg.Stripe.WebhookSecret,
		ticketCredentialService,
	)
	pilot, pilotErr := services.LoadCheckoutPilot(os.Getenv("OSMI_CHECKOUT_PILOT_MODE"), os.Getenv("OSMI_CHECKOUT_PILOT_FILE"))
	if pilotErr != nil {
		log.Print("checkout pilot policy unavailable; checkout is closed")
	}
	orderService.SetCheckoutPilot(pilot)
	paymentService.SetCheckoutPilot(pilot)
	if os.Getenv("OSMI_REQUIRE_CHECKOUT_ACCEPTANCE") == "true" {
		orderService.RequireCheckoutAcceptance()
		paymentService.RequireCheckoutAcceptance()
	}
	paymentService.SetTicketEmailOutbox(email.NewTicketEmailOutbox(database.Pool))

	// ================================================
	// HANDLERS
	// ================================================

	customerHandler := handlersgrpc.NewCustomerHandler(customerService)
	ticketHandler := handlersgrpc.NewTicketHandler(ticketService)
	buyerAuthorization := services.NewBuyerAuthorizationService(userRepo, customerRepo)
	buyerAuthorization.SetEventManagementRepos(eventRepo, organizerRepo)
	buyerAuthorization.SetOrderRepo(orderRepo)
	customerHandler.SetBuyerAuthorization(buyerAuthorization)
	ticketHandler.SetBuyerAuthorization(buyerAuthorization)
	eventHandler := handlersgrpc.NewEventHandler(eventService)
	eventHandler.SetEventAuthorization(buyerAuthorization)
	userHandler := handlersgrpc.NewUserHandler(userService, cfg.JWT.SecretKey)
	userHandler.SetBuyerAuthorization(buyerAuthorization)
	categoryHandler := handlersgrpc.NewCategoryHandler(categoryService)
	categoryHandler.SetEventAuthorization(buyerAuthorization)
	ticketTypeHandler := handlersgrpc.NewTicketTypeHandler(ticketTypeService)
	ticketTypeHandler.SetEventAuthorization(buyerAuthorization)
	orderHandler := handlersgrpc.NewOrderHandler(orderService)
	paymentHandler := handlersgrpc.NewPaymentHandler(paymentService)
	paymentHandler.SetBuyerAuthorization(buyerAuthorization)
	webhookHandler := handlersgrpc.NewWebhookHandler(paymentService)

	log.Println("✅ Handlers específicos creados")

	// Handler unificado
	handler := handlersgrpc.NewHandler(
		customerHandler,
		ticketHandler,
		userHandler,
		eventHandler,
		categoryHandler,
		ticketTypeHandler,
		orderHandler,
		paymentHandler,
		webhookHandler,
	)
	handler.SetOrganizerApplications(services.NewOrganizerService(organizerRepo), buyerAuthorization)
	if os.Getenv("OSMI_GUEST_PURCHASE_RECOVERY_ENABLED") == "true" {
		guestRecovery := services.NewGuestPurchaseRecovery(database.Pool)
		if os.Getenv("OSMI_BUYER_SUPPORT_ENABLED") == "true" {
			guestRecovery.EnableBuyerSupport(ticketCredentialService)
			ticketService.EnableBuyerSupportScanner()
			support := services.NewBuyerSupport(database.Pool, stripeClient.ReadSupportPayment)
			support.SetMeetingOrigin(os.Getenv("OSMI_SUPPORT_MEETING_ORIGIN"))
			handler.SetBuyerSupport(support)
		}
		handler.SetGuestPurchaseRecovery(guestRecovery)
	}
	// A5.1.22 remains disabled by default. Production enablement requires a
	// separate reviewed release after provider execution and reconciliation pass.
	if os.Getenv("OSMI_TICKET_REFUNDS_ENABLED") == "true" {
		refundService := services.NewTicketRefundRequestService(ticketRepo, buyerAuthorization)
		refundService.SetExecutionProvider(stripeClient, paymentRepo)
		paymentService.SetRefundReconciliationEnabled(true)
		handler.SetTicketRefundHandler(handlersgrpc.NewTicketRefundHandler(
			refundService,
		))
	}

	log.Println("✅ Handler unificado creado")

	// Iniciar servidor gRPC
	startServer(handler, cfg.GRPCPort, grpcServer)
}

func startServer(handler *handlersgrpc.Handler, port string, server *grpc.Server) {
	// Empty host preserves the existing production address; isolated tests set
	// OSMI_GRPC_BIND_HOST to 127.0.0.1.
	address := net.JoinHostPort(os.Getenv("OSMI_GRPC_BIND_HOST"), port)

	pb.RegisterOsmiServiceServer(server, handler)

	go func() {
		http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			if err := database.Pool.Ping(ctx); err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				w.Write([]byte(`{"status":"unhealthy"}`))
				return
			}

			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"status":"healthy","service":"osmi-server"}`))
		})

		// An optional bind host keeps isolated tests on loopback. Empty retains
		// the existing production listen address.
		healthAddress := net.JoinHostPort(os.Getenv("OSMI_HEALTH_BIND_HOST"), "8081")
		log.Printf("Health check en %s/health", healthAddress)
		http.ListenAndServe(healthAddress, nil)
	}()

	lis, err := net.Listen("tcp", address)
	if err != nil {
		log.Fatalf("❌ Error escuchando: %T", err)
	}

	log.Printf("🚀gRPC server en %s", address)

	if err := server.Serve(lis); err != nil {
		log.Fatalf("❌ Error sirviendo: %T", err)
	}
}
