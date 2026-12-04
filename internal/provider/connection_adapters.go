package provider

import "github.com/paradime-io/terraform-provider-paradime/internal/client"

// The warehouse settings of a connection: one attribute per warehouse, each an object of
// the warehouse's fields. The table follows WarehouseAdapterInput and the
// *ConnectionSettings types of the Admin API (gql/admin_api/warehouse_connections.py in the
// backend).

type fieldKind int

const (
	kindString fieldKind = iota
	kindBool
	kindStringList
)

type adapterField struct {
	// name is the Terraform attribute; gql the API's field, in input and settings alike.
	name, gql string
	kind      fieldKind
	// secret fields are write-only in the API: settings return only has, a flag that says
	// whether one is stored.
	secret bool
	has    string
	// values are the allowed values of an enum.
	values      []string
	description string
}

type adapterSpec struct {
	// name is the Terraform attribute; gql the field of WarehouseAdapterInput.
	name, gql   string
	description string
	// types are the warehouse types the API reports for a connection of this adapter.
	types  []string
	fields []adapterField
}

func str(name, gql, description string) adapterField {
	return adapterField{name: name, gql: gql, kind: kindString, description: description}
}

func enum(name, gql, description string, values ...string) adapterField {
	return adapterField{name: name, gql: gql, kind: kindString, values: values, description: description}
}

func boolean(name, gql, description string) adapterField {
	return adapterField{name: name, gql: gql, kind: kindBool, description: description}
}

func secret(name, gql, has, description string) adapterField {
	return adapterField{name: name, gql: gql, kind: kindString, secret: true, has: has, description: description}
}

const secretNote = " Write-only in Paradime: Terraform keeps the value you set, and shows a change only when Paradime reports none stored. Takes a value, or an external-secret reference, which keeps the value out of the Terraform state: an AWS Secrets Manager ARN, an Azure Key Vault secret URL or a GCP Secret Manager path (`projects/<project>/secrets/<name>`), with an optional `#<json_key>`."

var profileField = secret("profile", "profile", "hasProfile", "Extra dbt profile keys, as YAML. May hold secrets or external-secret references."+secretNote)

var schemaField = str("schema", "schema", "The schema dbt builds in.")

var adapterSpecs = []adapterSpec{
	{
		name: "snowflake", gql: "snowflake", types: []string{"SNOWFLAKE"},
		description: "A Snowflake connection with a service user. Snowflake no longer accepts passwords: sign in with a key pair, or, for `DEVELOPMENT_SHARED`, with Snowflake OAuth.",
		fields: []adapterField{
			str("account", "account", "The Snowflake account identifier."),
			str("role", "role", "The role dbt runs as."),
			str("database", "database", "The database dbt builds in."),
			str("warehouse", "warehouse", "The virtual warehouse dbt runs on."),
			schemaField,
			str("username", "username", "The service user's name."),
			boolean("use_key_pair_auth", "useKeyPairAuth", "Whether the user signs in with a key pair (`private_key`). Must be true unless `use_sso` is true. Paradime's default: true, except for `DEVELOPMENT_SHARED`."),
			boolean("use_sso", "useSso", "`DEVELOPMENT_SHARED` only: whether users sign in through Snowflake OAuth, with `client_id` and `client_secret`."),
			str("client_id", "clientId", "The OAuth client id, if the account uses one."),
			secret("private_key", "privateKey", "hasPrivateKey", "The user's private key, when `use_key_pair_auth` is true."+secretNote),
			secret("private_key_passphrase", "privateKeyPassphrase", "hasPrivateKeyPassphrase", "The private key's passphrase, if it has one."+secretNote),
			secret("client_secret", "clientSecret", "hasClientSecret", "The OAuth client secret, if the account uses one."+secretNote),
			profileField,
		},
	},
	{
		name: "bigquery", gql: "bigquery", types: []string{"BIGQUERY"},
		description: "A BigQuery connection.",
		fields: []adapterField{
			enum("connection_type", "connectionType", "How Paradime signs in: `SERVICE_ACCOUNT` or `OAUTH`.", "SERVICE_ACCOUNT", "OAUTH"),
			str("location", "location", "The dataset location, such as `EU`."),
			str("dataset_name", "datasetName", "The dataset dbt builds in."),
			str("execution_project", "executionProject", "The project queries are billed to, if not the key's."),
			str("project_id", "projectId", "`DEVELOPMENT_SHARED` only: the project users connect to."),
			str("client_id", "clientId", "`DEVELOPMENT_SHARED` only: the OAuth client id, if any."),
			str("cost_gcs_bucket_name", "costGcsBucketName", "`COST` only: the Cloud Storage bucket the audit log sink writes to."),
			{name: "cost_project_ids", gql: "costProjectIds", kind: kindStringList, description: "`COST` only: the projects whose cost Radar reads."},
			secret("service_account_json", "serviceAccountJson", "hasServiceAccountJson", "The service account key, as JSON."+secretNote),
			secret("client_secret", "clientSecret", "hasClientSecret", "`DEVELOPMENT_SHARED` only: the OAuth client secret, if any."+secretNote),
			profileField,
		},
	},
	{
		name: "databricks", gql: "databricks", types: []string{"DATABRICKS"},
		description: "A Databricks connection.",
		fields: []adapterField{
			str("host", "host", "The workspace host name."),
			str("http_path", "httpPath", "The SQL warehouse or cluster HTTP path."),
			str("catalog", "catalog", "The Unity Catalog catalog."),
			schemaField,
			secret("token", "token", "hasToken", "A personal access token."+secretNote),
			profileField,
		},
	},
	{
		name: "redshift", gql: "redshift", types: []string{"REDSHIFT"},
		description: "An Amazon Redshift connection.",
		fields: []adapterField{
			str("host_name", "hostName", "The cluster host name."),
			str("port", "port", "The port, such as `5439`."),
			str("database", "database", "The database dbt builds in."),
			schemaField,
			str("username", "username", "The user's name."),
			secret("password", "password", "hasPassword", "The user's password."+secretNote),
			profileField,
		},
	},
	{
		name: "duckdb", gql: "duckdb", types: []string{"DUCKDB"},
		description: "A DuckDB or MotherDuck connection, set up through its dbt profile.",
		fields: []adapterField{
			enum("connection_type", "connectionType", "Where the database lives: `DUCKDB`, a database file, or `MOTHERDUCK`.", "DUCKDB", "MOTHERDUCK"),
			schemaField,
			secret("profile", "profile", "hasProfile", "The dbt profile, as YAML, such as `path` and `motherduck_token`. Required for a new connection."+secretNote),
		},
	},
	{
		name: "firebolt", gql: "firebolt", types: []string{"FIREBOLT"},
		description: "A Firebolt connection.",
		fields: []adapterField{
			str("host_name", "hostName", "The API host name."),
			str("account_name", "accountName", "The Firebolt account."),
			str("database", "database", "The database dbt builds in."),
			str("engine_name", "engineName", "The engine dbt runs on."),
			schemaField,
			str("username", "username", "The service account id or user."),
			secret("password", "password", "hasPassword", "The password or service account secret."+secretNote),
			profileField,
		},
	},
	{
		name: "profile_connection", gql: "profileConnection", types: []string{"TRINO", "SQL_SERVER", "CLICKHOUSE", "FABRIC"},
		description: "A Trino, SQL Server, ClickHouse or Microsoft Fabric connection, set up through its dbt profile.",
		fields: []adapterField{
			enum("warehouse_type", "warehouseType", "The warehouse it opens: `TRINO`, `SQL_SERVER`, `CLICKHOUSE` or `FABRIC`.", "TRINO", "SQL_SERVER", "CLICKHOUSE", "FABRIC"),
			schemaField,
			secret("profile", "profile", "hasProfile", "The dbt profile, as YAML."+secretNote),
		},
	},
}

// adapterForType returns the adapter of a warehouse type the API reports; nil for a type
// this provider doesn't know.
func adapterForType(warehouseType string) *adapterSpec {
	for i := range adapterSpecs {
		for _, t := range adapterSpecs[i].types {
			if t == warehouseType {
				return &adapterSpecs[i]
			}
		}
	}
	return nil
}

var connectionScopes = []string{client.ScopeScheduler, client.ScopeAgent, client.ScopeDevelopmentShared, client.ScopeCost}

// developmentPersonalFields are the settings each user enters in their own IDE onboarding:
// a DEVELOPMENT_SHARED connection refuses them (personal_field_names in
// core/datawarehouses/dev_connection_specs.py in the backend).
var developmentPersonalFields = map[string][]string{
	"snowflake":          {"role", "database", "warehouse", "schema", "username", "private_key", "private_key_passphrase", "profile"},
	"bigquery":           {"dataset_name", "profile"},
	"databricks":         {"schema", "token", "profile"},
	"redshift":           {"database", "schema", "username", "password", "profile"},
	"duckdb":             {"schema", "profile"},
	"firebolt":           {"account_name", "database", "engine_name", "schema", "username", "password", "profile"},
	"profile_connection": {"schema"},
}
