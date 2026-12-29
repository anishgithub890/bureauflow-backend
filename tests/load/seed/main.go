// Command seed fills an empty BureauFlow for the load test: companies made through the API
// like real ones, then a bulk of old requests written straight into the database.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"
)

const (
	companies        = 100
	extraRequesters  = 50 // in the first company, to compete for one budget
	oldRequests      = 2_000
	oldRequestsFirst = 50_000 // the first company is a very large customer
	parallel         = 8
	keyID            = "load"
	tokenLifetime    = 3 * time.Hour
	largeBudget      = 100_000_000_000 // never runs out
	contestedBudget  = 1_000_000       // enough for 1,000 requests of AED 10
)

type user struct {
	Token        string `json:"token"`
	Role         string `json:"role"`
	Organization string `json:"organization"`
	Project      string `json:"project"`
	Category     string `json:"category"`
	Contested    string `json:"contested,omitempty"` // category whose budget everybody wants
	id           string
}

type seeder struct {
	api    string
	db     *pgxpool.Pool
	signer jose.Signer
}

func main() {
	log.SetFlags(0)
	if err := run(context.Background(), os.Getenv("API_URL"), os.Getenv("ADMIN_URL"), os.Getenv("LOAD_DIR")); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, api, database, dir string) error {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fmt.Errorf("generate key: %w", err)
	}
	keys := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: keyID, Algorithm: "RS256", Use: "sig"}}}
	if err := writeJSON(filepath.Join(dir, "public", "keys.json"), keys); err != nil {
		return err
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", keyID))
	if err != nil {
		return fmt.Errorf("prepare signer: %w", err)
	}
	db, err := pgxpool.New(ctx, database)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer db.Close()

	s := seeder{api: api, db: db, signer: signer}
	all := make([][]user, companies)
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(parallel)
	for i := range companies {
		group.Go(func() (err error) {
			all[i], err = s.company(groupCtx, i)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	if err := s.history(ctx); err != nil {
		return err
	}
	var users []user
	for _, members := range all {
		users = append(users, members...)
	}
	log.Printf("%d companies, %d users", companies, len(users))
	return writeJSON(filepath.Join(dir, "users.json"), users)
}

// company creates one customer with a project, a budget and one person per role.
func (s seeder) company(ctx context.Context, number int) ([]user, error) {
	admin, err := s.person(ctx, "admin", number, 0)
	if err != nil {
		return nil, err
	}
	if admin.Organization, err = s.create(ctx, admin, "/organizations", map[string]any{
		"name": fmt.Sprintf("Company %d", number), "slug": fmt.Sprintf("load-%d", number)}); err != nil {
		return nil, err
	}
	if admin.Project, err = s.create(ctx, admin, "/projects", map[string]any{"code": "P1", "name": "Tower"}); err != nil {
		return nil, err
	}
	if admin.Category, err = s.create(ctx, admin, "/cost-categories", map[string]any{"name": "Electrical"}); err != nil {
		return nil, err
	}
	members, err := s.members(ctx, admin, number)
	if err != nil {
		return nil, err
	}
	proposer, approver := members[2], members[3]
	if err := s.budget(ctx, proposer, approver, admin.Category, largeBudget); err != nil {
		return nil, err
	}
	if number > 0 {
		return append(members, admin), nil
	}
	contested, err := s.create(ctx, admin, "/cost-categories", map[string]any{"name": "Contested"})
	if err != nil {
		return nil, err
	}
	for i := range members {
		members[i].Contested = contested
	}
	return append(members, admin), s.budget(ctx, proposer, approver, contested, contestedBudget)
}

// members adds people directly, because invitations are limited to ten a minute.
func (s seeder) members(ctx context.Context, admin user, number int) ([]user, error) {
	roles := []string{"requester", "project_manager", "finance_approver", "finance_approver"}
	if number == 0 {
		for range extraRequesters {
			roles = append(roles, "requester")
		}
	}
	members := make([]user, 0, len(roles)+1)
	for i, role := range roles {
		member, err := s.person(ctx, role, number, i+1)
		if err != nil {
			return nil, err
		}
		member.Organization, member.Project, member.Category = admin.Organization, admin.Project, admin.Category
		if _, err := s.db.Exec(ctx, `
			WITH m AS (INSERT INTO memberships (id, organization_id, user_id) VALUES (uuidv7(), $1, $2) RETURNING id),
			p AS (INSERT INTO project_members (organization_id, project_id, membership_id) SELECT $1, $4, id FROM m)
			INSERT INTO member_roles (organization_id, membership_id, role_id, granted_by)
			SELECT $1, m.id, r.id, $5 FROM m, roles r WHERE r.organization_id = $1 AND r.key = $3`,
			member.Organization, member.id, role, member.Project, admin.id); err != nil {
			return nil, fmt.Errorf("add %s: %w", role, err)
		}
		members = append(members, member)
	}
	return members, nil
}

func (s seeder) budget(ctx context.Context, proposer, approver user, category string, amount int64) error {
	budget, err := s.create(ctx, proposer, "/budgets", map[string]any{"project_id": proposer.Project, "cost_category_id": category})
	if err != nil {
		return err
	}
	adjustment, err := s.create(ctx, proposer, "/budgets/"+budget+"/adjustments", map[string]any{"amount_minor": amount, "reason": "plan"})
	if err != nil {
		return err
	}
	_, err = s.create(ctx, approver, "/budget-adjustments/"+adjustment+"/approve", nil)
	return err
}

// person signs a token and calls the API once, which creates the account.
func (s seeder) person(ctx context.Context, role string, company, number int) (user, error) {
	email := fmt.Sprintf("user%d@company%d.test", number, company)
	now := time.Now()
	token, err := jwt.Signed(s.signer).Claims(map[string]any{
		"iss": "http://load.test", "aud": "bureauflow-api", "sub": uuid.NewString(), "typ": "Bearer",
		"iat": now.Unix(), "exp": now.Add(tokenLifetime).Unix(), "email": email, "email_verified": true, "name": role,
	}).Serialize()
	if err != nil {
		return user{}, fmt.Errorf("sign token: %w", err)
	}
	u := user{Token: token, Role: role}
	if err := s.call(ctx, u, http.MethodGet, "/me", nil, nil); err != nil {
		return user{}, err
	}
	if err := s.db.QueryRow(ctx, "SELECT id FROM users WHERE email = $1", email).Scan(&u.id); err != nil {
		return user{}, fmt.Errorf("find user: %w", err)
	}
	return u, nil
}

func (s seeder) create(ctx context.Context, u user, path string, body any) (string, error) {
	var reply struct {
		Data struct{ ID string }
	}
	err := s.call(ctx, u, http.MethodPost, path, body, &reply)
	return reply.Data.ID, err
}

func (s seeder) call(ctx context.Context, u user, method, path string, body, reply any) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.api+path, bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("prepare %s: %w", path, err)
	}
	req.Header.Set("Authorization", "Bearer "+u.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.NewString())
	if u.Organization != "" {
		req.Header.Set("X-Organization-Id", u.Organization)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("call %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	content, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, content)
	}
	if reply == nil {
		return nil
	}
	return json.Unmarshal(content, reply)
}

// history writes finished requests with lines and audit entries. Triggers are off only for
// this transaction; the rows are valid without them.
func (s seeder) history(ctx context.Context) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, statement := range []string{
		"SET LOCAL session_replication_role = replica",
		fmt.Sprintf(`CREATE TEMP TABLE old ON COMMIT DROP AS
			SELECT uuidv7() AS id, o.id AS organization_id, p.id AS project_id, c.id AS category_id, u.id AS user_id, i,
				now() - (i %% 700) * interval '1 day' - interval '1 day' AS at
			FROM organizations o
			JOIN projects p ON p.organization_id = o.id
			JOIN cost_categories c ON c.organization_id = o.id AND c.name = 'Electrical'
			JOIN users u ON u.email = 'user1@company' || substr(o.slug, 6) || '.test'
			CROSS JOIN LATERAL generate_series(1, CASE o.slug WHEN 'load-0' THEN %d ELSE %d END) i`, oldRequestsFirst, oldRequests),
		`INSERT INTO requisitions (id, organization_id, number, project_id, cost_category_id, requester_id, state, required_date, justification,
				net_minor, tax_minor, gross_minor, created_at, updated_at)
			SELECT id, organization_id, 'PR-2020-' || lpad(i::text, 6, '0'), project_id, category_id, user_id, 'CANCELLED', at::date + 14,
				(ARRAY['Cable for floor ','Pump for basement ','Paint for lobby ','Generator for site ','Tiles for unit '])[1 + i % 5] || i,
				20000, 1000, 21000, at, at FROM old`,
		`INSERT INTO requisition_lines (id, organization_id, requisition_id, position, description, unit, quantity, unit_price_minor, tax_rate_bps, net_minor, tax_minor, gross_minor)
			SELECT uuidv7(), organization_id, id, n, 'Item ' || n, 'pc', 1, 10000, 500, 10000, 500, 10500 FROM old, generate_series(1, 2) n`,
		`INSERT INTO audit_logs (id, organization_id, actor_id, action, entity_type, entity_id, correlation_id, created_at)
			SELECT uuidv7(), organization_id, user_id, a, 'requisition', id, 'load', at FROM old, unnest(ARRAY['requisition.created','requisition.cancelled']) a`,
	} {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return fmt.Errorf("write history: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	// Finish the work that the bulk caused now, not during the measurement.
	for _, statement := range []string{"VACUUM ANALYZE", "CHECKPOINT"} {
		if _, err := s.db.Exec(ctx, statement); err != nil {
			return fmt.Errorf("%s: %w", statement, err)
		}
	}
	return nil
}

func writeJSON(path string, value any) error {
	content, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil { //nolint:gosec // read by another container; test tokens only
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
