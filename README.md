# Terraform Provider for Paradime

Manage [Paradime](https://www.paradime.io) with Terraform, through the Paradime Admin and Bolt
APIs: workspaces, environments, warehouse connections, git, users and API keys, environment
variables, alerts, integrations, budgets, Bolt schedules and Trigger URLs, and DinoAI agents.

> **Status: pre-release.** Not yet on the Terraform Registry.

## What it manages

| Type | Name | |
|---|---|---|
| Resource | `paradime_workspace` | Workspaces (company token) |
| Resource | `paradime_environment` | Bolt (`SCHEDULER`) and DinoAI agent (`AGENT`) environments |
| Resource | `paradime_warehouse_connection` | Warehouse connections: Bolt, agent, shared Code IDE and Radar cost |
| Resource | `paradime_integration` | Credential-based integrations: Looker, Fivetran, Datadog, Tableau, Power BI and others |
| Resource | `paradime_consumption_budget` | Monthly DinoAI consumption budgets: company, workspace, user, agents |
| Resource | `paradime_environment_variable` | One environment variable of the workspace or of an environment |
| Resource | `paradime_alert_notifications` | Where the workspace's Bolt system alerts go: admins' email, Slack |
| Resource | `paradime_bolt_schedule` | Bolt schedules created in the UI or through the API (not those in `paradime_schedules.yml`) |
| Resource | `paradime_bolt_trigger_url` | Trigger URLs that start a Bolt schedule, with their secrets |
| Resource | `paradime_git_deploy_key` | The workspace's deploy key, and its rotation |
| Resource | `paradime_git_repository` | The workspace's git repository: deploy key, GitHub App or GitLab |
| Resource | `paradime_user` | Workspace users: invitations, roles, deactivation |
| Resource | `paradime_auto_join_domains` | Email domains whose users join a workspace without an invitation |
| Resource | `paradime_company_api_key` | Company API keys (company token) |
| Resource | `paradime_workspace_api_key` | Workspace API keys |
| Resource | `paradime_dinoai_agent` | DinoAI agent definitions (not those from `.dinoai/agents/`) |
| Resource | `paradime_dinoai_agent_graph` | Which DinoAI agents delegate to which, per workspace |
| Resource | `paradime_dinoai_settings` | A workspace's DinoAI settings |
| Data source | `paradime_workspace` | The workspace and its settings |
| Data source | `paradime_environment` | One environment, by slug |
| Data source | `paradime_environments` | Every environment, optionally of one type |
| Data source | `paradime_environment_variables` | The names of the workspace's or an environment's variables |
| Data source | `paradime_bolt_schedules` | Bolt schedules created in the UI or through the API |
| Data source | `paradime_setup_status` | The workspace's onboarding checklist |
| Data source | `paradime_users` | A workspace's members, former members and invitees |
| Action | `paradime_deploy_bolt_schedules` | Deploy the workspace's Bolt schedules from `paradime_schedules.yml` and wait for it (Terraform 1.14+) |

See [`docs/`](docs/) for every attribute, and [`examples/`](examples/) for usage.

## Using the provider

```terraform
terraform {
  required_providers {
    paradime = {
      source = "paradime-io/paradime"
    }
  }
}

provider "paradime" {}  # reads PARADIME_API_ENDPOINT and PARADIME_API_SECRET

resource "paradime_environment" "ci" {
  slug   = "ci"
  type   = "SCHEDULER"
  name   = "CI"
  branch = "develop"
}
```

Every workspace has a default Bolt and agent environment: import them to manage them (see
[`examples/resources/paradime_environment`](examples/resources/paradime_environment)). In older
workspaces the default Bolt environment is the built-in `production`; in newer ones its slug is
generated, and is the `default_bolt_environment` of `paradime_workspace`.

Credentials work as in the [Paradime Python SDK](https://github.com/paradime-io/paradime-python-sdk):

| Setting | Environment variable | |
|---|---|---|
| `api_endpoint` | `PARADIME_API_ENDPOINT` | The API endpoint shown with your API credentials. |
| `api_secret` | `PARADIME_API_SECRET` | A bearer token (`prdm_wsp_...` or `prdm_cmp_...`), or a legacy API secret. |
| `api_key` | `PARADIME_API_KEY` | Only for a legacy key and secret pair. |
| `workspace_uid` | `PARADIME_WORKSPACE_UID` | The workspace a company token (`prdm_cmp_...`) manages. Resources can override it. |

## Developing

Requires Go (see `go.mod`) and Terraform 1.5 or later.

```sh
make build      # build the provider
make test       # run every test against an in-process fake of the Admin API
make lint       # golangci-lint
make generate   # format examples and regenerate docs/ — commit the result
```

`make test` runs the real Terraform binary against a fake Paradime API
(`internal/provider/fake_api_test.go`), so it needs no credentials. The fake follows the
backend's rules (`business_logic/external_api/admin/` in `paradime-backend`): change it when
they change. It uses `terraform` from
`TF_ACC_TERRAFORM_PATH` when set, and downloads it otherwise.

`make testacc` runs the acceptance tests against a real account. Each test creates its own
workspace, `tf-acc-...`, and deletes it at the end. They need a company token with every
capability, on the Enterprise plan.
Warehouse connections use an in-memory DuckDB database, so no warehouse is needed.

```sh
export PARADIME_API_ENDPOINT=...
export PARADIME_API_SECRET=prdm_cmp_...
export PARADIME_WORKSPACE_UID=...   # a workspace of the token's, read but not changed
make testacc
```

Some paths need a workspace that is already set up: a connected repository, connected
integrations, members. `PARADIME_ACC_EXISTING_WORKSPACE=1` runs those tests against
`PARADIME_WORKSPACE_UID` (`internal/provider/acceptance_existing_test.go`). They import its
repository and integrations without changing them, and deploy its Bolt schedules.
`PARADIME_ACC_MEMBER_EMAIL` adds a test that changes that member's role and back, and
deactivates and reactivates them. `PARADIME_ACC_PLATFORM_BUDGET=1` adds one that creates and
deletes the company's budget, which needs a token granted every workspace.

To try a local build with Terraform, add a dev override to `~/.terraformrc`:

```hcl
provider_installation {
  dev_overrides {
    "paradime-io/paradime" = "/path/to/go/bin"
  }
  direct {}
}
```

then `make install`, and run `terraform plan` in a configuration (skip `terraform init`).

### Layout

- `internal/client`: a Go client for the Admin GraphQL API. It mirrors the Python SDK's
  `AdminTransport`: the same auth headers, typed error codes, retries on `RATE_LIMITED` and
  redaction of the company token from the endpoint. The GraphQL documents are the SDK's.
- `internal/provider`: the provider, resources and data sources
  ([terraform-plugin-framework](https://developer.hashicorp.com/terraform/plugin/framework)).

## Releasing

Push a `vX.Y.Z` tag. The `Release` workflow builds the binaries with GoReleaser and signs
the checksums with the GPG key in the `GPG_PRIVATE_KEY` and `GPG_PASSPHRASE` secrets. Once
the repository is public and registered on the Terraform Registry with that key's public
half, the Registry publishes each release.
