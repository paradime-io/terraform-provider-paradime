# Terraform Provider for Paradime

[![Tests](https://github.com/paradime-io/terraform-provider-paradime/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/paradime-io/terraform-provider-paradime/actions/workflows/test.yml)
[![Release](https://img.shields.io/github/v/release/paradime-io/terraform-provider-paradime)](https://github.com/paradime-io/terraform-provider-paradime/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Manage [Paradime](https://www.paradime.io) with Terraform: workspaces, environments, warehouse
connections, git, users, API keys, integrations, budgets, Bolt schedules and DinoAI
agents. The provider calls the Paradime Admin and Bolt APIs; the Admin API is available on the
Enterprise plan.

- Documentation: [Terraform Registry](https://registry.terraform.io/providers/paradime-io/paradime/latest/docs), or [`docs/`](docs/) in this repository
- Examples: [`examples/`](examples/)
- Changes: [`CHANGELOG.md`](CHANGELOG.md)

## Quick start

```terraform
terraform {
  required_providers {
    paradime = {
      source  = "paradime-io/paradime"
      version = "~> 0.1"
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

```sh
export PARADIME_API_ENDPOINT=...      # shown with your API credentials
export PARADIME_API_SECRET=prdm_wsp_... # or a company token, prdm_cmp_...
terraform init && terraform plan
```

Requires Terraform 1.5 or later. The `paradime_deploy_bolt_schedules` action needs Terraform 1.14
or later.

## Authentication

Generate API credentials in **Workspace Settings > API Keys**, or in the account settings for a
company token; see [API keys](https://docs.paradime.io/developers/api-keys). Give the key the
capabilities for what your configuration manages.

| Setting | Environment variable | |
|---|---|---|
| `api_endpoint` | `PARADIME_API_ENDPOINT` | The API endpoint shown with your API credentials. |
| `api_secret` | `PARADIME_API_SECRET` | A bearer token (`prdm_wsp_...` for one workspace, `prdm_cmp_...` for a company), or a legacy API secret. |
| `api_key` | `PARADIME_API_KEY` | Only for a legacy key and secret pair. |
| `workspace_uid` | `PARADIME_WORKSPACE_UID` | The workspace a company token manages. Resources can override it. |

A company token can create workspaces and manage several from one configuration: set
`workspace_uid` on a resource to target another workspace.

## What it manages

| Area | Resources | Data sources |
|---|---|---|
| Workspaces | `paradime_workspace` | `paradime_workspace` |
| Environments | `paradime_environment`, `paradime_environment_variable` | `paradime_environment`, `paradime_environments`, `paradime_environment_variables` |
| Warehouses | `paradime_warehouse_connection` | |
| Git | `paradime_git_deploy_key`, `paradime_git_repository` | `paradime_setup_status` |
| Users and keys | `paradime_user`, `paradime_auto_join_domains`, `paradime_company_api_key`, `paradime_workspace_api_key` | `paradime_users` |
| Integrations | `paradime_integration` | |
| Budgets | `paradime_consumption_budget` | |
| Bolt | `paradime_bolt_schedule`, `paradime_bolt_trigger_url` | `paradime_bolt_schedules` |
| DinoAI | `paradime_dinoai_agent`, `paradime_dinoai_agent_graph`, `paradime_dinoai_settings` | |

One action, `paradime_deploy_bolt_schedules`, deploys a workspace's Bolt schedules and waits
for the result. Every resource can be imported; each resource's page shows its import ID.

## Support

Report a bug or ask for a feature in [GitHub issues](https://github.com/paradime-io/terraform-provider-paradime/issues).
For help with your Paradime account, contact Paradime support.

## Developing

Requires Go (see `go.mod`) and Terraform 1.5 or later.

```sh
make build      # build the provider
make test       # run the tests against an in-process fake of the API
make lint       # golangci-lint
make generate   # format examples and regenerate docs/ (needs terraform 1.14+ on PATH)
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

Add the release to `CHANGELOG.md` on `main`. Then run the `Release` workflow from the Actions
tab on `main` with the version, such as `v0.2.0`, or push a `vX.Y.Z` tag on `main`. The workflow
builds the binaries with GoReleaser and signs the checksums with the GPG key in the
`GPG_PRIVATE_KEY` and `GPG_PASSPHRASE` secrets. The Terraform Registry publishes each GitHub
release of the `paradime-io` namespace, whose signing key is that key's public half.

## License

[MIT](LICENSE)
