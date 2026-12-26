# lockbox-nl2sql-odoo-demo

External Go microservice for local-LLM **NL-to-SQL** over Odoo PostgreSQL invoices (`account_move`).

The model never sees raw Odoo joins or writes directly to the database. It receives a compact, flat virtual schema from `schema_odoo_invoices.json`, generates a simple `SELECT`, and the Go service wraps it into a **Zero-View CTE** (`WITH v_lb_invoices AS (...)`) and executes it inside a read-only PostgreSQL transaction.

![LockBox NL-to-SQL button inside Odoo](docs/nl2sql-result.png)

![Query result and generated Zero-View CTE](docs/nl2sql-sql.png)

## Why an External Go Service?

* **Zero-View CTE:** No custom PostgreSQL views, no triggers, and no schema changes inside Odoo's database.
* **Odoo version agnostic:** Reads only standard, long-standing PostgreSQL columns (`account_move`, `res_partner`, `res_currency`). Works out of the box across Odoo versions (pinned to `odoo:20.0` in this demo compose stack for reproducibility).
* **On-premise & private:** Runs locally against `llama-server` with a `.gguf` model. Invoice data never leaves your server.
* **Read-only guardrails:** Rejects non-`SELECT` statements, multi-statement queries, and DDL/write keywords before executing inside `BEGIN READ ONLY`.
* **Small footprint:** Single static Go binary (`CGO_ENABLED=0`) with embedded HTML templates (`go:embed`).

## Model Choice & Download

This demo uses **`gemma-4-E2B-it-Q4_K_M.gguf`** by default.

### Why this model?
* **Runs on modest hardware (CPU or small GPU):** It is compact enough to run locally inside `llama-server` without expensive server GPUs, which matches the target on-premise SMB deployment.
* **Good enough for flat-schema SQL:** Because the Go service uses a **Zero-View CTE** (`v_lb_invoices`) instead of asking the LLM to write multi-table Odoo joins, a small instruction-tuned model (`E2B-it`) reliably produces accurate `SELECT`, `WHERE`, `GROUP BY`, and `ORDER BY` queries.
* **Predictable with `--reasoning off`:** Running `llama-server` with `--reasoning off` prevents verbose chain-of-thought output and keeps responses strictly focused on SQL.
* **Swappable:** Any GGUF model served by an OpenAI-compatible `llama-server` endpoint can be used instead by changing `LLM_MODEL_PATH` in `.env` (for example, larger models if you have a dedicated GPU and want faster or more complex analytical queries).

### Where to download
Download the `Q4_K_M` GGUF quantization of `gemma-4-E2B-it` from Hugging Face (for example, from the `unsloth` or `ggml-org` GGUF repositories) and place it in `./models/`:

```bash
mkdir -p models
# Place gemma-4-E2B-it-Q4_K_M.gguf into ./models/
# Or download directly via Hugging Face CLI:
huggingface-cli download unsloth/gemma-4-E2B-it-GGUF gemma-4-E2B-it-Q4_K_M.gguf --local-dir ./models
```

Then verify that `.env` points to it:
```env
LLM_MODEL_PATH=./models/gemma-4-E2B-it-Q4_K_M.gguf
```

## Quick Start

### 1. Configure `.env`
Copy `.env.example` to `.env` and point `LLM_MODEL_PATH` to your local `.gguf` model file:

```bash
cp .env.example .env
```

### 2. Start the stack
```bash
docker compose up --build -d
```

Check that the Go service is up:
```bash
curl -s http://localhost:8097/health
```
Expected response:
```json
{"engine":"lockbox_nl2sql","service":"nl2sql","status":"ok"}
```

### 3. Initialize Odoo database and demo data (first run only)
Because `docker-compose.yml` starts PostgreSQL with only the system `postgres` database, the `odoo` database must be created through Odoo's web UI first:

1. Open `http://localhost:8069` in your browser.
2. Create a database named **`odoo`** (check the **`Demo data`** box so sample invoices and partners are loaded).
3. In **Apps**, activate **Invoicing**.

### 4. Query invoices
Open `http://localhost:8097`, pick one of the example chips or type a question (for example, `Total invoiced amount by partner, highest first`), and click **Run**. Expand **Generated SQL (Model SQL + Zero-View CTE)** to inspect both the model output and the final query sent to PostgreSQL.

### 5. Add a button inside Odoo (no custom module required)
To open the NL-to-SQL UI straight from Odoo's menu bar:

1. Activate **Developer Mode** in Odoo (`Settings -> Activate the developer mode`).
2. Go to **Settings -> Technical -> User Interface -> Menu Items** and click **New**.
3. Fill in the menu item fields:
   * **Menu:** `LockBox NL-to-SQL`
   * **Parent Menu:** `Invoicing`
   * **Sequence:** `20`
   * **Action:** choose **`ir.actions.act_url`**, then create the action inline with:
     * **Action Name:** `LockBox NL-to-SQL`
     * **Target Window:** `New Window` (`new`)
     * **Action URL:** `http://localhost:8097`
4. Save both records and refresh the page (`F5`) — **LockBox NL-to-SQL** will appear in the top menu bar.

## Configuration

* `nl2sql/schema_odoo_invoices.json` — defines the flat column list shown to the LLM and the underlying `cte_sql` mapping to Odoo tables.
* `.env` — PostgreSQL credentials, `LLM_MODEL_PATH`, `LLM_SERVER_URL`, and `NL2SQL_PORT` (default `8097`).

## Clean Up

To stop and remove containers, networks, and demo database volumes:

```bash
docker compose down -v --rmi local
```

## Contact

Need a custom local-LLM NL-to-SQL microservice for Odoo, or want to discuss licensing **LockBox Analytics**?

- **Email:** [gennadiy.konev@gmail.com](mailto:gennadiy.konev@gmail.com)
- **LinkedIn:** [linkedin.com/in/gennadiy-konev](https://www.linkedin.com/in/gennadiy-konev/)
- **Articles (Medium):** [medium.com/@gennadiy.konev](https://medium.com/@gennadiy.konev)
