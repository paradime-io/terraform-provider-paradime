# Terraform Provider for Paradime

Manage [Paradime](https://www.paradime.io) with Terraform, through the Paradime Admin and Bolt
APIs.

> **Status: pre-release.** Not yet on the Terraform Registry.

## What it manages

| Area | Resources | Data sources |
|---|---|---|
| Workspaces | `paradime_workspace` | `paradime_workspace` |
| Environments | `paradime_environment`, `paradime_environment_variable` | `paradime_environment`, `paradime_environments`, `paradime_environment_variables` |
| Warehouses | `paradime_warehouse_connection` | |
| Git | `paradime_git_deploy_key`, `paradime_git_repository` | `paradime_setup_status` |
| Users and keys | `paradime_user`, `paradime_auto_join_domains`, `paradime_company_api_key`, `paradime_workspace_api_key` | `paradime_users` |
| Alerts | `paradime_alert_notifications` | |
| Integrations | `paradime_integration` | |
| Budgets | `paradime_consumption_budget` | |
| Bolt | `paradime_bolt_schedule`, `paradime_bolt_trigger_url` | `paradime_bolt_schedules` |
| DinoAI | `paradime_dinoai_agent`, `paradime_dinoai_agent_graph`, `paradime_dinoai_settings` | |

One action, `paradime_deploy_bolt_schedules`, deploys a workspace's Bolt schedules and waits
for the result (Terraform 1.14 or later).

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

provider "paradime" {} # reads PARADIME_API_ENDPOINT and PARADIME_API_SECRET

resource "paradime_environment" "ci" {
  slug   = "ci"
  type   = "SCHEDULER"
  name   = "CI"
  branch = "develop"
}
```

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
make test       # run the tests against an in-process fake of the API
make lint       # golangci-lint
make generate   # format examples and regenerate docs/ (needs terraform on PATH)
```

`make test` runs the real Terraform binary against the fake API, so it needs no credentials.
It uses `TF_ACC_TERRAFORM_PATH` when set, and downloads Terraform otherwise.

`make testacc` runs the acceptance tests against a real account, with a company token that has
every capability. Each test creates a `tf-acc-...` workspace and deletes it at the end.

```sh
export PARADIME_API_ENDPOINT=...
export PARADIME_API_SECRET=prdm_cmp_...
export PARADIME_WORKSPACE_UID=...
make testacc
```

`PARADIME_ACC_EXISTING_WORKSPACE=1` adds the tests that need an existing workspace with a
connected repository, integrations and members: they run against `PARADIME_WORKSPACE_UID`.
`PARADIME_ACC_MEMBER_EMAIL` adds one that changes that member's role, and deactivates and
reactivates them.

To try a local build, add a dev override to `~/.terraformrc`, run `make install`, and run
`terraform plan` (without `terraform init`):

```hcl
provider_installation {
  dev_overrides {
    "paradime-io/paradime" = "/path/to/go/bin"
  }
  direct {}
}
```

## Releasing

Push a `vX.Y.Z` tag. The `Release` workflow builds the binaries with GoReleaser and signs the
checksums with the GPG key in the `GPG_PRIVATE_KEY` and `GPG_PASSPHRASE` secrets. Once the
repository is public and registered on the Terraform Registry with that key's public half,
the Registry publishes each release.
