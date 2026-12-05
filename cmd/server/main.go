package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"go-fhir-phase1/internal/handler"
	"go-fhir-phase1/internal/integration"
	"go-fhir-phase1/internal/middleware"
	"go-fhir-phase1/internal/migrations"
	"go-fhir-phase1/internal/repository"
	"go-fhir-phase1/internal/service"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

func main() {
	err := godotenv.Load()
	if err != nil {
		log.Println("No .env file found, using system environment variables")
	}

	connStr := os.Getenv("DATABASE_URL")
	if connStr == "" {
		log.Fatal("DATABASE_URL environment variable is not set")
	}
	apiToken := os.Getenv("API_TOKEN")
	if apiToken == "" {
		log.Fatal("API_TOKEN environment variable is not set")
	}

	pool, err := pgxpool.New(context.Background(), connStr)
	if err != nil {
		log.Fatalf("Unable to connect to database: %v", err)
	}
	defer pool.Close()
	startupCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := pool.Ping(startupCtx); err != nil {
		log.Fatalf("Database connectivity check failed: %v", err)
	}

	patientRepo := repository.NewPatientRepository(pool)
	patientService := service.NewPatientService(patientRepo)
	patientHandler := handler.NewPatientHandler(patientService)

	obsRepo := repository.NewObservationRepository(pool)
	obsService := service.NewObservationService(obsRepo)
	obsHandler := handler.NewObservationHandler(obsService)

	condRepo := repository.NewConditionRepository(pool)
	condService := service.NewConditionService(condRepo)
	condHandler := handler.NewConditionHandler(condService)

	if err := patientRepo.InitTable(startupCtx); err != nil {
		log.Fatalf("Failed to initialize patient table: %v", err)
	}
	if err := obsRepo.InitTable(startupCtx); err != nil {
		log.Fatalf("Failed to initialize observation table: %v", err)
	}
	if err := condRepo.InitTable(startupCtx); err != nil {
		log.Fatalf("Failed to initialize condition table: %v", err)
	}
	if err := migrations.Apply(startupCtx, pool); err != nil {
		log.Fatalf("Failed to apply integration database migrations: %v", err)
	}
	seedIntegrationMappings(startupCtx, pool)
	// One configured synthetic source for this first slice. Scope never comes
	// from incoming JSON; this does not provide multi-tenant authorization.
	integrationHandler := handler.NewIntegrationHandler(
		integration.NewService(integration.NewPostgresStore(pool)),
		integration.Scope{TenantID: "synthetic-demo", SourceID: "synthetic-lis"},
	)

	mux := http.NewServeMux()
	for path, fn := range map[string]http.HandlerFunc{
		"/api/v1/Patient":             patientHandler.HandlePatient,
		"/api/v1/Observation":         obsHandler.HandleObservation,
		"/api/v1/Condition":           condHandler.HandleCondition,
		"/api/v1/integration/results": integrationHandler.HandleResults,
	} {
		protected := middleware.AuthMiddleware(apiToken, fn)
		mux.HandleFunc(path, protected)
		mux.HandleFunc(path+"/", protected)
	}
	mux.HandleFunc("GET /health", handler.Health(pool))
	server := &http.Server{
		Addr: ":8080", Handler: middleware.RequestTimeout(mux),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
	}
	fmt.Println("FHIR R4 learning server running on http://localhost:8080")
	log.Fatal(server.ListenAndServe())
}

// seedIntegrationMappings ensures a local demo Patient (preferring identifier 00001)
// has explicit patient and order mappings for the synthetic-lis source.
func seedIntegrationMappings(ctx context.Context, pool *pgxpool.Pool) {
	var targetPatientID string
	err := pool.QueryRow(ctx, `
		SELECT id FROM patients
		WHERE deleted_at IS NULL
		ORDER BY (CASE WHEN data @> '{"identifier":[{"value":"00001"}]}'::jsonb THEN 0 ELSE 1 END), id
		LIMIT 1
	`).Scan(&targetPatientID)
	if err != nil {
		log.Printf("Notice: no active patient found to seed integration mappings: %v", err)
		return
	}

	if _, err := pool.Exec(ctx, `
		INSERT INTO integration_patient_mappings
			(tenant_id, source_id, identifier_system, identifier_value, patient_id)
		VALUES
			('synthetic-demo', 'synthetic-lis', 'https://example.org/synthetic-lis/patients', '00001', $1)
		ON CONFLICT (tenant_id, source_id, identifier_system, identifier_value)
		DO UPDATE SET patient_id = EXCLUDED.patient_id
	`, targetPatientID); err != nil {
		log.Printf("Failed to seed integration patient mapping: %v", err)
		return
	}

	if _, err := pool.Exec(ctx, `
		INSERT INTO integration_order_mappings
			(tenant_id, source_id, identifier_system, identifier_value, patient_id, order_key)
		VALUES
			('synthetic-demo', 'synthetic-lis', 'https://example.org/synthetic-lis/orders', 'SYN-ORDER-1', $1, 'known-synthetic-order')
		ON CONFLICT (tenant_id, source_id, identifier_system, identifier_value)
		DO UPDATE SET patient_id = EXCLUDED.patient_id, order_key = EXCLUDED.order_key
	`, targetPatientID); err != nil {
		log.Printf("Failed to seed integration order mapping: %v", err)
	}
}
