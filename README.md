# Repo Backup CLI

A command-line tool for backing up private GitHub repositories from an organization to local storage or remote object storage.

## Overview

Repo Backup CLI (rbk) provides functionality to:

- List all private repositories (archived ones included) that the GitHub App can access in an organization
- Create local backups of repositories as archive files
- Create remote backups to object storage (Azure Blob Storage or S3-compatible storage)

The backup mirrors every private repository of the organization with `git clone --mirror`, one at a time, and streams them into a single `.tar.gz` archive written to a local file or uploaded to your storage backend. See [Archive contents](#archive-contents).

## Storage Backends

The CLI supports two different storage backends for remote backups:

### Azure Blob Storage

Azure Blob Storage is Microsoft's object storage solution for the cloud. To use Azure Blob Storage as your backend:

- Set `STORAGE_BACKEND=azure` in your configuration
- Configure the following environment variables:
  - `AZURE_STORAGE_ACCOUNT_NAME` - Your Azure Storage account name
  - `AZURE_STORAGE_API_KEY` - **(Optional)** Your Azure Storage account key
  - `AZURE_STORAGE_ACCOUNT_URL` - Your Azure Storage account URL
  - `AZURE_STORAGE_CONTAINER_NAME` - Your Azure Storage container name

When `AZURE_STORAGE_API_KEY` is empty, the CLI authenticates with Microsoft Entra ID through [`DefaultAzureCredential`](https://learn.microsoft.com/azure/developer/go/sdk/authentication/credential-chains#defaultazurecredential-overview): a managed identity when running in Azure, or your `az login` session locally. The identity needs the `Storage Blob Data Contributor` role on the container.

### S3-Compatible Object Storage

The CLI also supports S3-compatible object storage services (such as MinIO, AWS S3, DigitalOcean Spaces, etc.). To use S3-compatible storage:

- Set `STORAGE_BACKEND=object` in your configuration
- Configure the following environment variables:
  - `OBJECT_STORAGE_ENDPOINT` - The endpoint URL of your S3-compatible service
  - `OBJECT_STORAGE_ACCESS_KEY` - Your access key
  - `OBJECT_STORAGE_SECRET_KEY` - Your secret key
  - `OBJECT_STORAGE_BUCKET_NAME` - The bucket name where backups will be stored
  - `OBJECT_STORAGE_USE_SSL` - Whether to use SSL (true/false, defaults to true)

## Development Setup

### Install Dependencies

This project requires several development dependencies which can be installed using Homebrew:

```bash
# Install all dependencies using the included Brewfile
brew bundle
```

### Configuration

You can use the included `justfile` to set up the environment:

```bash
just setup
```

The above command will create a `.env` file in the root directory from the `.env.template` file. You should replace the variables in it with the correct values.

## Building from Source

### Prerequisites

- [Go 1.27.3+](https://golang.org/doc/install) - The project requires Go version 1.27.3 or later
- [Just](https://github.com/casey/just) - **(Optional)** Command runner for development tasks (installable via `brew install just`)
- [Git 2.31+](https://git-scm.com/downloads) - The backup mirrors each repository with `git clone --mirror`. The CLI passes the installation token to `git` through `GIT_CONFIG_*` environment variables, never on the command line, and ignores your global and system Git configuration

### Clone the Repository

```bash
git clone https://github.com/kumojin/repo-backup-cli.git
cd repo-backup-cli
```

### Install Dependencies

Install all development dependencies using the included Brewfile:

```bash
brew bundle
```

This will install Go, Just, and other required tools.

### Build the Binary

You can build the project using either Go directly or the included Justfile:

#### Using Go

```bash
go build -o rbk .
```

#### Using Just

```bash
just build
```

Both commands will create an executable binary named `rbk` in the current directory.

### Install Globally (Optional)

To install the binary globally so you can run `rbk` from anywhere:

```bash
go install .
```

This will install the binary to your `$GOPATH/bin` directory (make sure it's in your `$PATH`).

### Verify Installation

Test that the binary works correctly:

```bash
./rbk --help
```

Or if you installed globally:

```bash
rbk --help
```

## Usage

### Basic Command Structure

```
rbk [command] [flags]
```

### Global Flags

- `-c, --config` - Path to environment configuration file (default: ".env")
- `-o, --organization` - GitHub organization to use

### Environment variables

The CLI uses an env file (`.env` by default) as its config:

- `GITHUB_APP_ID` - The numeric ID of the GitHub App the CLI authenticates as
- `GITHUB_APP_KEY_ID` - The Azure Key Vault URL of the App's private key, without a version to always use the latest one (`https://<vault>.vault.azure.net/keys/<name>`). See [GitHub App authentication](#github-app-authentication)
- `SENTRY_DSN` - **(Optional)** Your Sentry DSN in case you want to capture logs and errors. With a DSN, `rbk backup remote` also reports each run to the Sentry Crons monitor `repo-backup-job` (weekly, Sunday 00:00 UTC, 30 min margin, 2 h max runtime): an `in_progress` check-in when it starts, then `ok` or `error`. Sentry raises an issue when a run fails or does not happen at all. `backup local` and `repos` never report to the monitor.
- `STORAGE_BACKEND` - The storage backend to use (`azure` or `object`)

**For Azure Blob Storage (`STORAGE_BACKEND=azure`):**

- `AZURE_STORAGE_ACCOUNT_NAME` - Your Azure Storage account name
- `AZURE_STORAGE_API_KEY` - **(Optional)** Your Azure Storage account key. Leave empty to authenticate with Microsoft Entra ID
- `AZURE_STORAGE_ACCOUNT_URL` - Your Azure Storage account URL
- `AZURE_STORAGE_CONTAINER_NAME` - Your Azure Storage container name

**For S3-Compatible Storage (`STORAGE_BACKEND=object`):**

- `OBJECT_STORAGE_ENDPOINT` - The endpoint URL of your S3-compatible service
- `OBJECT_STORAGE_ACCESS_KEY` - Your access key
- `OBJECT_STORAGE_SECRET_KEY` - Your secret key
- `OBJECT_STORAGE_BUCKET_NAME` - The bucket name where backups will be stored
- `OBJECT_STORAGE_USE_SSL` - Whether to use SSL (true/false)

> You can also export the variables in your environment and the CLI will pick them up

### Available Commands

#### List Repositories

List all private repositories, archived ones included, that the GitHub App can access in the specified organization. Used primarily for debugging.

```bash
rbk repos
```

#### Backup Repositories

Create a backup of repositories from an organization:

```bash
rbk backup [local|remote]
```

##### Local Backup

Save the backup archive to local storage:

```bash
rbk backup local
```

This will save the archive as `archive.tar.gz` in the current directory, readable only by your user. The archive is written to a temporary file next to it and moved into place at the end: if the backup aborts, the temporary file is deleted and any previous `archive.tar.gz` is left untouched.

##### Remote Backup

Upload the backup archive to your configured object storage backend:

```bash
rbk backup remote
```

This will create a blob/object with the name format `YYYY-MM-DDTHHMMSSZ-org-backup.tar.gz` (the UTC time the run started) and upload it to your configured storage container/bucket (Azure Blob Storage or S3-compatible storage). The archive is streamed: nothing is written to local disk except the repository being mirrored. Each run gets its own blob, and on Azure the upload fails rather than replace an existing blob. S3-compatible storage has no such check: two runs started in the same second would write the same object, and the second replaces the first.

This only stops the tool from overwriting its own backups. Anyone holding the storage credentials can still overwrite or delete them. To protect backups against that, enable an immutability (WORM) policy, soft delete or versioning on the Azure container, or Object Lock or versioning on the S3 bucket.

If the backup aborts (no installation token, listing or upload failure, `SIGTERM`), the upload is cancelled and no blob is created.

#### Archive contents

```
manifest.json           run date, organization, each repository's metadata and refs, failed repositories
repos/<repo>/git/       bare mirror of the repository (all branches, tags and refs)
repos/<repo>/wiki/      bare mirror of the wiki, when the wiki is enabled and has pages
repos/<repo>/issues.json every issue with its comments, full timeline and reactions, as returned by GitHub's GraphQL API
repos/<repo>/pulls.json  every pull request with its comments, reviews, review threads, full timeline and reactions
repos/<repo>/labels.json, milestones.json, commit_comments.json, branch_protections.json
org/teams.json          every team with its members (and their role) and repositories (and their permission)
```

`manifest.json` is the last entry of the archive. A field GitHub could not resolve (a deleted author, for example) is exported as `null` and listed under the repository's `warnings`. Reactions keep their exact count per emoji; on pull requests, their comments and commit comments, the list of who reacted stops at 10 per emoji to keep the export within GitHub's rate limit. To restore a repository, extract it and clone from the mirror: `git clone repos/<repo>/git <repo>`.

#### Failures

Each repository gets 3 attempts. A repository that still fails is left out of the archive and listed in `manifest.json` with the reason; the other repositories are still backed up, the archive is still written, and the command exits with an error so the failure is noticed.

## Example

```bash
# List all private repos in the organization
rbk repos --organization myorg

# Create a local backup of repositories
rbk backup local --organization myorg

# Create a remote backup to object storage
rbk backup remote --organization myorg --config custom.env
```

## Development

### Debug Configuration

VS Code launch configurations are provided in the `.vscode/launch.json` file for debugging for all operations above.

### Using the Justfile

This project includes a `justfile` with common development tasks. Use the following command to list them all:

```bash
just
```

## GitHub App authentication

The CLI authenticates as a **GitHub App**, never with a personal access token. The App's private key lives in Azure Key Vault as a non-exportable key: the CLI never sees it, it asks Key Vault to sign the App's JWT, then exchanges the JWT for a one-hour installation token.

> **Breaking change in v0.3.0:** `CLI_GITHUB_TOKEN` is no longer read. Set `GITHUB_APP_ID` and `GITHUB_APP_KEY_ID` instead.

### The App

- Owned by the organization, **private** (installable only on that organization), no webhook, no callback URL.
- Installed on **All repositories**, so new repositories are backed up without any manual step.
- Permissions, all **read-only**:
  - Repository: `Contents`, `Metadata`, `Issues`, `Pull requests`, `Administration`
  - Organization: `Members`

The CLI finds the installation on its own from `--organization`; there is no installation ID to configure.

### The private key in Key Vault

- Import the PEM downloaded from GitHub as a software RSA key that can only sign, then delete every copy of the PEM:

  ```bash
  az keyvault key import --vault-name <vault> --name <name> --pem-file <app>.private-key.pem --protection software --ops sign
  ```

- The identity running the CLI needs the custom role `repo-backup-key-signer` on that key. The role grants `Microsoft.KeyVault/vaults/keys/sign/action` and nothing else: no read, decrypt or export. In Azure, only the job's managed identity holds it. Do not use the built-in `Key Vault Crypto User` role instead, it grants far more than signing.
- The CLI authenticates to Key Vault with [`DefaultAzureCredential`](https://learn.microsoft.com/azure/developer/go/sdk/authentication/credential-chains#defaultazurecredential-overview), the same credential as the storage backend.

### Running locally

Nobody holds the signing role permanently. To debug locally, sign in with `az login`, then assign yourself the signing role on the key for the session only. The `trap` removes the assignment even if `rbk` fails:

```bash
key_scope="$(az keyvault show --name <vault> --query id -o tsv)/keys/<name>"
me="$(az ad signed-in-user show --query id -o tsv)"
trap 'az role assignment delete --assignee "$me" --role repo-backup-key-signer --scope "$key_scope"' EXIT
az role assignment create --assignee "$me" --role repo-backup-key-signer --scope "$key_scope"
rbk repos --organization <org>
```

### Rotating the key

1. Generate a new private key for the App in GitHub.
2. Import it under the same key name: Key Vault creates a new version, and the CLI uses it right away because `GITHUB_APP_KEY_ID` has no version.
3. Run a backup to check it works.
4. Delete the old key in GitHub, and every copy of the new PEM.
