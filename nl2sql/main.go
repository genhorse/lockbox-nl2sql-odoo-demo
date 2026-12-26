package main

import (
    "bytes"
    "context"
    "database/sql"
    "embed"
    "encoding/json"
    "fmt"
    "html/template"
    "io"
    "log"
    "net/http"
    "os"
    "regexp"
    "strings"
    "time"

    _ "github.com/lib/pq"
)

//go:embed templates/*.html
var templateFS embed.FS

type ColumnDef struct {
    Name string `json:"name"`
    Type string `json:"type"`
    Note string `json:"note"`
}

type SchemaConfig struct {
    ViewName    string      `json:"view_name"`
    Description string      `json:"description"`
    Columns     []ColumnDef `json:"columns"`
    CTESQL      string      `json:"cte_sql"`
}

type Message struct {
    Role    string `json:"role"`
    Content string `json:"content"`
}

type ChatRequest struct {
    Messages    []Message `json:"messages"`
    Temperature float64   `json:"temperature"`
    MaxTokens   int       `json:"max_tokens"`
}

type ChatResponse struct {
    Choices []struct {
	Message Message `json:"message"`
    } `json:"choices"`
}

type PageData struct {
    Question      string
    ModelSQL      string
    ExecutableSQL string
    Columns       []string
    Rows          [][]string
    RowCount      int
    LLMDuration   string
    DBDuration    string
    Error         string
    Examples      []string
}

type Server struct {
    cfg      SchemaConfig
    llmURL   string
    db       *sql.DB
    tmpl     *template.Template
    examples []string
}

var forbiddenSQL = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE|DROP|ALTER|TRUNCATE|CREATE|GRANT|REVOKE|COPY|EXECUTE)\b`)

func envOrDefault(key, fallback string) string {
    if v := strings.TrimSpace(os.Getenv(key)); v != "" {
	return v
    }
    return fallback
}

func buildSystemPrompt(cfg SchemaConfig) string {
    var b strings.Builder
    b.WriteString("You are a PostgreSQL expert. Generate a single valid PostgreSQL SELECT query for the user question.\n")
    b.WriteString("Return ONLY the SQL query, no markdown, no explanations.\n\n")
    b.WriteString(fmt.Sprintf("-- %s\n", cfg.Description))
    b.WriteString(fmt.Sprintf("CREATE VIEW %s (\n", cfg.ViewName))
    for i, col := range cfg.Columns {
	comma := ","
	if i == len(cfg.Columns)-1 {
	    comma = ""
	}
	b.WriteString(fmt.Sprintf("    %-16s %-8s%s -- %s\n", col.Name, col.Type, comma, col.Note))
    }
    b.WriteString(");")
    return b.String()
}

func cleanSQL(raw string) string {
    s := strings.TrimSpace(raw)
    s = strings.TrimPrefix(s, "```sql")
    s = strings.TrimPrefix(s, "```")
    s = strings.TrimSuffix(s, "```")
    s = strings.TrimSpace(s)
    s = strings.TrimRight(s, ";")
    return strings.TrimSpace(s)
}

func validateReadOnly(query string) error {
    upper := strings.ToUpper(strings.TrimSpace(query))
    if !strings.HasPrefix(upper, "SELECT") && !strings.HasPrefix(upper, "WITH") {
	return fmt.Errorf("only SELECT queries are allowed")
    }
    if strings.Contains(query, ";") {
	return fmt.Errorf("multiple SQL statements are not allowed")
    }
    if forbiddenSQL.MatchString(query) {
	return fmt.Errorf("query contains a forbidden write or DDL keyword")
    }
    return nil
}

func (s *Server) askLLM(ctx context.Context, question string) (string, time.Duration, error) {
    reqBody := ChatRequest{
	Messages: []Message{
	    {Role: "system", Content: buildSystemPrompt(s.cfg)},
	    {Role: "user", Content: question},
	},
	Temperature: 0.0,
	MaxTokens:   256,
    }

    payload, err := json.Marshal(reqBody)
    if err != nil {
	return "", 0, err
    }

    req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.llmURL, bytes.NewBuffer(payload))
    if err != nil {
	return "", 0, err
    }
    req.Header.Set("Content-Type", "application/json")

    client := &http.Client{Timeout: 90 * time.Second}
    start := time.Now()
    resp, err := client.Do(req)
    dur := time.Since(start)
    if err != nil {
	return "", dur, fmt.Errorf("LLM request failed: %w", err)
    }
    defer resp.Body.Close()

    body, err := io.ReadAll(resp.Body)
    if err != nil {
	return "", dur, err
    }
    if resp.StatusCode != http.StatusOK {
	return "", dur, fmt.Errorf("LLM HTTP %d: %s", resp.StatusCode, string(body))
    }

    var result ChatResponse
    if err := json.Unmarshal(body, &result); err != nil {
	return "", dur, fmt.Errorf("LLM JSON parse failed: %w", err)
    }
    if len(result.Choices) == 0 {
	return "", dur, fmt.Errorf("LLM returned empty choices")
    }

    return cleanSQL(result.Choices[0].Message.Content), dur, nil
}

func (s *Server) runReadOnlyQuery(ctx context.Context, query string) ([]string, [][]string, time.Duration, error) {
    start := time.Now()
    tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
    if err != nil {
	return nil, nil, time.Since(start), err
    }
    defer tx.Rollback()

    rows, err := tx.QueryContext(ctx, query)
    if err != nil {
	return nil, nil, time.Since(start), err
    }
    defer rows.Close()

    cols, err := rows.Columns()
    if err != nil {
	return nil, nil, time.Since(start), err
    }

    var result [][]string
    for rows.Next() {
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
	    ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
	    return nil, nil, time.Since(start), err
	}
	rowStr := make([]string, len(cols))
	for i, v := range vals {
	    switch val := v.(type) {
	    case nil:
		rowStr[i] = ""
	    case []byte:
		rowStr[i] = string(val)
	    case time.Time:
		rowStr[i] = val.Format("2006-01-02")
	    default:
		rowStr[i] = fmt.Sprintf("%v", val)
	    }
	}
	result = append(result, rowStr)
    }
    if err := rows.Err(); err != nil {
	return nil, nil, time.Since(start), err
    }
    return cols, result, time.Since(start), nil
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
    w.Header().Set("Content-Type", "application/json")
    _ = json.NewEncoder(w).Encode(map[string]string{
	"status":  "ok",
	"service": "nl2sql",
	"engine":  "lockbox_nl2sql",
    })
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
    data := PageData{Examples: s.examples}

    if r.Method == http.MethodPost {
	question := strings.TrimSpace(r.FormValue("q"))
	data.Question = question
	if question == "" {
	    data.Error = "Please enter a question."
	} else {
	    modelSQL, llmDur, err := s.askLLM(r.Context(), question)
	    data.LLMDuration = fmt.Sprintf("%.2fs", llmDur.Seconds())
	    data.ModelSQL = modelSQL
	    if err != nil {
		data.Error = err.Error()
	    } else if err := validateReadOnly(modelSQL); err != nil {
		data.Error = fmt.Sprintf("Blocked unsafe query: %v", err)
	    } else {
		execSQL := fmt.Sprintf("WITH %s AS (\n%s\n)\n%s", s.cfg.ViewName, s.cfg.CTESQL, modelSQL)
		data.ExecutableSQL = execSQL
		cols, rows, dbDur, err := s.runReadOnlyQuery(r.Context(), execSQL)
		data.DBDuration = fmt.Sprintf("%dms", dbDur.Milliseconds())
		if err != nil {
		    data.Error = fmt.Sprintf("PostgreSQL error: %v", err)
		} else {
		    data.Columns = cols
		    data.Rows = rows
		    data.RowCount = len(rows)
		}
	    }
	}
    }

    w.Header().Set("Content-Type", "text/html; charset=utf-8")
    if err := s.tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
	log.Printf("template error: %v", err)
    }
}

func main() {
    listenAddr := envOrDefault("LISTEN_ADDR", ":8097")
    schemaFile := envOrDefault("SCHEMA_FILE", "schema_odoo_invoices.json")
    llmURL := envOrDefault("LLM_SERVER_URL", "http://llama:8088/v1/chat/completions")

    pgHost := envOrDefault("PG_HOST", "db")
    pgPort := envOrDefault("PG_PORT", "5432")
    pgUser := envOrDefault("PG_USER", "odoo")
    pgPass := envOrDefault("PG_PASSWORD", "myodoo_secret")
    pgDB := envOrDefault("PG_DB", "odoo")
    dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
	pgHost, pgPort, pgUser, pgPass, pgDB)

    cfgBytes, err := os.ReadFile(schemaFile)
    if err != nil {
	log.Fatalf("failed to read %s: %v", schemaFile, err)
    }
    var cfg SchemaConfig
    if err := json.Unmarshal(cfgBytes, &cfg); err != nil {
	log.Fatalf("invalid JSON in %s: %v", schemaFile, err)
    }

    tmpl, err := template.ParseFS(templateFS, "templates/*.html")
    if err != nil {
	log.Fatalf("failed to parse templates: %v", err)
    }

    db, err := sql.Open("postgres", dsn)
    if err != nil {
	log.Fatalf("sql.Open failed: %v", err)
    }
    defer db.Close()

    srv := &Server{
	cfg:    cfg,
	llmURL: llmURL,
	db:     db,
	tmpl:   tmpl,
	examples: []string{
	    "Show all unpaid customer invoices",
	    "Total invoiced amount by partner, highest first",
	    "Posted vendor bills ordered by due date",
	    "Count invoices grouped by payment_state",
	},
    }

    mux := http.NewServeMux()
    mux.HandleFunc("/health", srv.handleHealth)
    mux.HandleFunc("/", srv.handleIndex)

    log.Printf("nl2sql listening on %s (LLM: %s, DB: %s:%s/%s)", listenAddr, llmURL, pgHost, pgPort, pgDB)
    log.Fatal(http.ListenAndServe(listenAddr, mux))
}