# Governance

Who runs DeskDB, who can reach what, and how somebody gets more access. How to contribute is in [CONTRIBUTING.md](CONTRIBUTING.md).

## People and roles

| Role | Who | What they do |
|---|---|---|
| Maintainer | [@Delogon](https://github.com/Delogon) | Decides what goes in, reviews and merges pull requests, cuts releases, answers vulnerability reports and enforces the [Code of Conduct](CODE_OF_CONDUCT.md). |
| Contributor | Everybody who opens an issue or a pull request | Proposes changes from a fork. Has no write access. |

There is one maintainer today. Decisions are made in the open, in issues and pull requests. When there is disagreement, the maintainer decides and says why.

## Access to sensitive resources

| Resource | Who has access |
|---|---|
| Repository settings, rules and Actions secrets | The maintainer |
| Merging into `main` | The maintainer, only through a pull request with green checks. The rules have no exception list. Dependabot's patch and minor updates merge by themselves once the checks pass. |
| Private vulnerability reports | The maintainer |
| Releases and container images | Built, signed and published by the release workflow. Only the maintainer can push the version tag that starts it. Nobody holds a signing key. |
| Documentation website | Published from `main` by a workflow |

## Getting more access

Nobody gets write access, access to secrets or access to private reports by default or automatically. Before somebody becomes a maintainer or gets any of these:

1. They have contributed for a while, and their merged changes and reviews show good judgement, also about security.
2. The maintainers review that record and check that the account belongs to the person they have worked with. Every maintainer must agree.
3. The account has two-factor authentication on.
4. They get the lowest access that the task needs, and this page is updated in a pull request.

Access is removed when it is no longer needed, after six months without activity, or at once when an account may be compromised.

As soon as there is a second maintainer, changes to `main` will need an approval by somebody other than the author.
