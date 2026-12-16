# Code of Conduct

We are committed to creating a welcoming and inclusive environment for all contributors.
As such, we have adopted the following code of conduct, which all contributors are expected to follow:

- Be respectful of others. Harassment or discrimination of any kind will not be tolerated.
- Be mindful of your language and behavior when communicating with others.
- Be open-minded and willing to learn from others.

# Contributing Guidelines

We welcome contributions to this repository. Here are some guidelines to follow when contributing:

- Make sure your code follows the [Effective Go](https://golang.org/doc/effective_go.html).
- Run the tests and make sure they pass before submitting your changes.
- Make sure you ran the formatter and the linters before submitting your code:
  - `make fmt`
  - `make lint`
- Create a pull request, follow the PR template to fill the description.
- The maintainers will review your pull request and may request changes or ask questions.
    - Try to rebase your PR against main on a regular basis.
    - Try to avoid merging in main your branch instead of rebasing.
- Add your PR to the merge queue after getting at least one approval (two are preferable on larger PRs).
  The queue rebases the PR on `main`, runs the required checks again, and merges the PR when they pass.

## PR titles

PRs are squash-merged. The PR title becomes the commit subject on `main`,
and the PR description becomes the commit body. Commits inside the PR do
not reach `main`, so you can push review fixes as separate commits.

The PR title follows
[Conventional Commits](https://www.conventionalcommits.org/):

```
type(scope): subject
```

- **type** is one of:

  | Type | Use it for | Version bump |
  |------|------------|--------------|
  | `feat` | A new resource, data source, field or behaviour | minor |
  | `fix` | A bug fix | patch |
  | `docs` | Docs, examples and templates only | none |
  | `build` | Dependencies, Makefile, GoReleaser | none |
  | `ci` | GitHub workflows | none |
  | `test` | Tests only | none |
  | `refactor` | A code change with no change in behaviour | none |
  | `chore` | Other maintenance | none |
  | `revert` | A revert of an earlier PR | depends |

  Use `feat`, not `feature`.
- **scope** is optional. Use the name of the package directory that
  changes: `cluster`, `vpcpeering`, `allowlistrule`, `connection`,
  `cqlauth`, `serverless`, `stack`, `scylla` (the API client) or
  `provider`. Use `deps` for dependency updates.
- **subject** is in the imperative mood ("add", not "added"). It starts
  with a lowercase letter and has no period at the end. Aim for 50
  characters or fewer for the full title. CI doesn't check the length.
- A breaking change has `!` before the colon, for example
  `feat(cluster)!: remove node_count`. See rule 11 below.

## Review rules

The main rule: an upgrade must never surprise an existing user. The author
checks each rule before asking for review. The reviewer checks them again.

1. **Upgrade plans "No changes".** A resource made by the last release
   must plan "No changes" with the new build. A new field on an existing
   resource is Optional. Make it also Computed only when the API sets a
   value the user did not set. A Computed field keeps its last value when
   the user removes it from the configuration.
2. **Old state keeps working.** If you rename a field or change its type,
   increase `SchemaVersion` by 1 and add a state upgrader that converts the
   old state.
3. **No ForceNew means a real Update.** Each field is ForceNew, or Update
   sends the new value to the API. An Update that does nothing or always
   fails is a bug. `providertest.CheckInPlaceFields` checks this in the
   unit tests of each resource. It changes each field without ForceNew to
   two new values. The plans must replace the resource, or Update must send
   a request for each value, and the two requests must be different. Only a field in
   `Fixture.DeleteOnly`, such as `backup_retention_days`, can reach the API
   in Delete instead. Each such field must be in the config of a fixture.
   The check does not add or remove a whole block. The known bugs are in
   `providertest.BrokenFields`, and their check must fail. When a fix makes
   a field in that list pass, remove the field from the list.
4. **The docs say when a change replaces the resource.** Put it in the
   field's `Description`.
5. **Gone on the server means gone from state.** When the API says that the
   object does not exist, Read calls `d.SetId("")` and Delete returns no
   error.
6. **Fail in plan, not in apply.** Check values with `ValidateDiagFunc`,
   `ConflictsWith` or `CustomizeDiff` where you can.
7. **Save the ID early.** Call `d.SetId` as soon as the API returns the ID,
   before you wait for the object to be ready.
8. **Handle every status.** A wait loop handles each status that the API can
   return and gives a clear message for each.
9. **Tests come in the same PR.** A change in behaviour has unit tests,
   against a fake API where the code calls the API. A new resource
   also has an acceptance test with an import step. A bug fix has a test
   that fails without the fix.
10. **One PR makes one change.** One feature or one bug fix, with its tests
    and docs. Try to stay below about 400 changed lines, not counting
    generated docs. Stacked PRs are fine when each one has one purpose.
11. **Breaking changes only in a major version.** First warn in one
    release. Put `!` in the PR title and add a before and after
    example to the changelog entry.
12. **Docs come from the schema.** Do not edit `docs/` by hand. Change the
    `Description`, `examples/` or `templates/`, run `make generate`, and
    commit the result. CI fails when `docs/` does not match.
13. **Every user-visible change has a changelog entry.** See
    [Changelog](#changelog).
14. **Every new error says what the user can do.** Make the error with
    `diagerr` from `internal/provider/diagerr`. The summary tells what
    failed and gives the resource ID. The detail gives the cause, such as
    the API error code and message, and then the action. Do not show
    internal data, such as a Go struct, a request URL or a request body.
    Wrap a cause that the configuration can correct in `diagerr.Config`.
    An error of a plan check names the argument and its value, and tells
    the rule that the value breaks.

## Changelog

Each PR that changes what users see adds a changelog entry: a change to a
resource, a data source, a field, the provider behaviour or a deprecation.
The release notes of the next version are made from these entries. A PR
that changes only tests, CI or internal code needs no entry. Add the
`no-changelog` label to it instead. CI checks for the entry or the label.
Dependabot PRs are skipped.

Put the entry in `.changelog/<PR number>.txt`. Open the PR first to get
the number. Each entry is a fenced block of the form
`` ```release-note:<type> ``. One file can have more than one block. Use
one block for each change. Select the type from this table:

| Type | Use it when |
|---|---|
| `breaking-change` | A configuration that worked fails, or a plan replaces resources |
| `new-resource` | The PR adds a resource. The text is only the name, for example `scylladbcloud_cluster` |
| `new-data-source` | The PR adds a data source. The text is only the name |
| `feature` | A new capability |
| `enhancement` | A new field, a new check or better output of an existing resource |
| `bug` | The behaviour was wrong |
| `note` | A deprecation, a supported version or other information |

Release notes must be short and have the same form, so that users read
them. The text of each block has these rules:

- It is one line and one sentence, without a period at the end.
- It starts with `provider:`, `resource/scylladbcloud_<name>:` or
  `data-source/scylladbcloud_<name>:`. The name must have a page in
  `docs/`.
- The text after the prefix has at most 100 characters.
- It starts with a verb in the imperative. Use the verb that best says
  what the user gets now, for example `Show`, `Stop`, `Support` or `Fix`.
  Use `Fix` only with a concrete symptom, such as an empty value, a crash
  or a false change in every plan.
- When it helps, add a condition (`when …`, `for …`), so that users know
  if the entry concerns them.
- It does not say why or how. The release notes link to the PR, so put
  the details in the PR description or in the docs.

Good entries:

````markdown
```release-note:bug
resource/scylladbcloud_cluster: Show a clear error when you update a cluster that was deleted outside Terraform
```

```release-note:bug
resource/scylladbcloud_cluster_connection: Stop a false `data` change in every plan for an AWS VPC peering
```

```release-note:enhancement
resource/scylladbcloud_cluster: Add `replication_factor` for new Standard and X Cloud clusters
```
````

Bad entries:

````markdown
```release-note:bug
resource/scylladbcloud_cluster: Fix the error of an update when the cluster was deleted outside Terraform
```

```release-note:bug
resource/scylladbcloud_cluster: Importing a CQL cluster no longer causes a replace on the next plan
```

```release-note:enhancement
resource/scylladbcloud_cluster: Add `replication_factor`. It defaults to 3, and a change replaces the cluster
```
````

The first bad entry uses `Fix` without a concrete symptom. The second
does not start with a verb in the imperative. The third has two
sentences.

CI runs `scripts/changelog-check.sh` on the entry of the PR. It checks
the prefix, the length, the capital letter, one sentence and the period.
It does not check the verb. Run it before you push:

```sh
scripts/changelog-check.sh .changelog/<PR number>.txt
```

## Generated-only resources

`scylladbcloud_stack` exists only for the GCP BYOA and BYOK templates that
`siren-byok` generates. It has no docs page, examples or acceptance tests on
purpose. Do not remove it or change its schema, token format or provider
arguments (`endpoint`, `metadata`, `trace`) without the Cloud BYOx squad.

# Running Tests

## Unit Tests

Run unit tests with:

```bash
make test
```

The tests in `internal/provider/config_errors_test.go` plan invalid
configurations with Terraform and check the error that the user sees. They
use a fake API and create nothing. They use the `terraform` binary in
`PATH`, or download the latest version when `PATH` has none. Add a case
there when you add a validator, a `ConflictsWith` rule or a check in
`CustomizeDiff`. A case with `xfail` is an expected failure: the plan
accepts its invalid value today, so the test reports it as skipped. When
you add its check, the case passes and the test fails: remove `xfail`, and
set `err` to the exact message.

Any test can mark an expected failure with `xfail.Run` from
`internal/xfail`. It works like a strict `xfail` in pytest: a failure
skips the test, and a pass fails it. Give it the ticket that fixes the
failure:

```go
xfail.Run(t, "CLOUD-5786", func(t *xfail.T) {
	resource.UnitTest(t, testCase)
})
```

## Acceptance Tests

Acceptance tests create real resources in ScyllaDB Cloud, so they require valid credentials and may incur costs.

### Environment Variables

`.envrc.example` lists these variables. Copy it to `.envrc`, set the
values, and load it with `source .envrc` or with
[direnv](https://direnv.net/). Git ignores `.envrc`, so your token stays
out of the repository.

| Variable | Description | Required |
|----------|-------------|----------|
| `SCYLLADB_CLOUD_TOKEN` | API token for authentication | Yes |
| `SCYLLADB_CLOUD_ENDPOINT` | API endpoint, for example `https://api.cloud.scylladb.com` | Yes |
| `SCYLLADB_CLOUD_TRACE` | Trace ID that the API calls send. Without it, each run makes a new one | No |
| `TEST_SCYLLADB_CLOUD_GCP_BYOA_ID` | GCP BYOA credential ID | For the GCP BYOA tests only |
| `TEST_SCYLLADB_CLOUD_EAR_KEY_ID` | Customer-managed key ID for encryption at rest | For the encryption key tests only |
| `TEST_SCYLLADB_CLOUD_PEER_VPC_ID`, `TEST_SCYLLADB_CLOUD_PEER_ACCOUNT_ID`, `TEST_SCYLLADB_CLOUD_PEER_CIDR` | An AWS VPC in `us-east-1` for the VPC peering in `basicAWS` and `TestAccScyllaDBCloudVPCPeering_cidrInPlaceAWS`. Its CIDR must not overlap `10.0.0.0/16`, the range of the test clusters. `cidrInPlaceAWS` also accepts the peering with the AWS provider, so it needs AWS credentials of the peer account | No. Without them, `basicAWS` skips the VPC peering, and `cidrInPlaceAWS` skips |
| `TEST_SCYLLADB_CLOUD_REGION_PEER_VPC_ID`, `TEST_SCYLLADB_CLOUD_REGION_PEER_ACCOUNT_ID`, `TEST_SCYLLADB_CLOUD_REGION_PEER_CIDR`, `TEST_SCYLLADB_CLOUD_REGION_PEER_REGION` | An AWS VPC in a region where ScyllaDB Cloud does not deploy clusters, such as `eu-central-2`, and that region. Its CIDR must not overlap `10.0.0.0/16`, the range of the test clusters | No. Without them, `TestAccScyllaDBCloudVPCPeering_awsPeerRegion` skips |
| `TEST_SCYLLADB_CLOUD_TGW_ID`, `TEST_SCYLLADB_CLOUD_TGW_RAM_ARN`, `TEST_SCYLLADB_CLOUD_TGW_CIDR` | An AWS transit gateway in `us-east-1` for the cluster connection in `basicAWS`, the ARN of the RAM share that shares it with the ScyllaDB Cloud account, and the CIDR of the network behind it. The gateway must accept shared attachments automatically. The CIDR must not overlap `10.0.0.0/16` | No. Without them, `basicAWS` skips the cluster connection |

### Running Acceptance Tests

Run the smoke set, for a pull request. It creates one cluster on AWS, one on
GCP and one from an old provider release, so it takes about 30 minutes:

```bash
make testacc-short
```

Run all acceptance tests, for a release or a nightly run:

```bash
make testacc
```

A new acceptance test is long by default: start it with
`acctest.SkipIfShort(t)`. Leave the call out only when the test must run for
each pull request, and check on an existing cluster when you can.

Run a specific test:

```bash
make testacc run=TestAccScyllaDBCloudCluster_basicAWS
```

List all acceptance tests:

```bash
make list-testacc
```

The debug logs are off by default, because they are very long. To write
them to one file for each test, set the log level and a path with `%s`,
which Terraform replaces with the test name. Keep the logs out of the
repository, because they contain API requests:

```bash
mkdir -p /tmp/tf-acc-logs
TF_LOG=DEBUG TF_ACC_LOG=DEBUG TF_LOG_PATH_MASK=/tmp/tf-acc-logs/%s.log \
  make testacc run=TestAccScyllaDBCloudCluster_basicAWS
```

`TF_LOG` sets the level of the provider log and `TF_ACC_LOG` sets the level
of the Terraform log. Without `TF_LOG_PATH_MASK`, the logs go to the test
output.

The Terraform configurations of the acceptance tests are in
`internal/provider/testdata`, not in Go strings. Most tests use
`testdata/cluster` and set its variables with `testAccAWSClusterVars` or
`testAccGCPClusterVars`. A test of an upgrade from an old release pins that
release in its own directory, under `required_providers`. `make lint` runs
`terraform fmt -check` on these files.

Each cluster configuration has a `cidr_block` variable. Set it with
`acctest.ClusterCIDR`, through `testAccClusterNameVars` or the helpers
above. Each cluster then gets its own `/23` in `10.0.0.0/16`, so that the
clusters of parallel tests do not overlap.

### Terraform Versions

The provider supports Terraform 1.5 and later. The acceptance tests use
the `terraform` binary on your `PATH`. To test with a specific version,
set `TF_ACC_TERRAFORM_VERSION`. The test framework then downloads that
version and checks its checksum:

```bash
TF_ACC_TERRAFORM_VERSION=1.5.7 make testacc run=TestAccScyllaDBCloudCluster_basicAWS
```

A test that needs a newer Terraform than 1.5 must say so with a
`TerraformVersionChecks` entry from the `tfversion` package, for example
`tfversion.SkipBelow(tfversion.Version1_8_0)`. The test then skips on
older versions and does not fail. When you raise the minimum version,
change it in this section, in the provider docs
(`templates/index.md.tmpl`), in `acceptance-weekly.yml` and in the
description of the `terraform` input of `acceptance.yml`.

### Leaked Clusters

A test destroys its cluster at the end. A run that stops early, for
example on a timeout, a Ctrl+C or a cancelled CI job, leaves its clusters
running, and they cost money. Each test resource has a name that starts
with `tf-acc-test-`: give a new one its name with `acctest.RandomName`.

To delete what earlier runs left behind:

```bash
make sweep
```

The sweeper deletes every cluster whose name starts with `tf-acc-test-` in
the account of `SCYLLADB_CLOUD_TOKEN`, and logs each one. It does not touch
other clusters. Do not run it while acceptance tests run on the same
account: it also deletes their clusters.

Before it deletes a private cluster, the sweeper deletes the cluster's
VPC peerings and connections and waits until they are gone. A cluster
delete does not delete its VPC peerings, and after the delete they cannot
be listed. So if this step fails, the sweeper keeps the cluster: run
`make sweep` again. The sweeper cannot clean the AWS side of a peering,
in the peer VPC.

The sweeper reports a cluster as deleted only when its delete request
completes.

### Acceptance Tests in CI

The `Acceptance tests` workflow (`acceptance.yml`) runs the acceptance
tests on `main`. Two schedules call it, and each one sets its inputs:

| Workflow | When | Tests | Terraform |
|---|---|---|---|
| `acceptance-nightly.yml` | each night | full set | latest |
| `acceptance-weekly.yml` | each Sunday | smoke set | 1.5.7, the minimum |

You can also start it from the Actions tab (**Acceptance tests → Run
workflow**, from `main`). A manual run selects the environment, `staging`
or `lab`, and the Terraform version: `latest` (the default) or a version
such as `1.9.8`, for example to check a bug report from a user of that
version. It can also set a `-run` filter or run only the smoke set.
Before a release, start a manual run with `1.5.7`.

A full run without a `-run` filter starts the slowest test, the encryption
mode test, in its own process next to the other tests. If it starts last in
the same process, it runs alone for most of its time. Its cluster uses
`acctest.SlowTestClusterCIDR`, because each process gives out the
`acctest.ClusterCIDR` blocks from the start. The events of this process are
in `go-test-slow.json`, and its output is in `slow-test.txt`.

The credentials and the Slack webhook come from the protected GitHub
environment with the same name. Each environment has its own account.
`acceptance.yml` lists what an environment needs. The scheduled runs use
`staging`.

Each run sweeps leaked clusters before and after the tests. Only one run
at a time uses an environment: a new run waits for the current one. A
failed scheduled run posts to Slack. A manual run posts only when you
turn on its `notify` input.

The make targets run the tests through
[gotestsum](https://github.com/gotestyourself/gotestsum), from the `tool`
list in `go.mod`. During a run, the job log shows each test when it ends,
and its output opens on a click. The run summary lists the result of each
test and the output of the failed tests. The
`acceptance-logs-<environment>` artifact has all the test events in
`go-test.json` and one debug log for each test.
