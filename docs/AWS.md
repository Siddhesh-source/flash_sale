# Hosting on AWS: scope

Status: **plan only.** Nothing described here has been built or tried. Prices and rules were read on 2026-12-25.

**Goal:** a public link that lasts, within $120 of AWS credit. Then one short, measured run on a production layout.

## 1. What the credit allows

The credit has to last. On the Free account plan, the account ends [after six months or when the credit is gone](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier-plans.html), whichever is first. $120 over six months is **$20 a month**.

> **The site disappears when the Free plan ends.** AWS suspends the account and [keeps the data for 90 days](https://aws.amazon.com/free/free-tier-faqs/). Before that date, upgrade to the Paid plan or take the link off your resume. The recorded rush on GitHub Pages stays either way.

AWS's own pages disagree on whether credit lasts 6 or 12 months. The Billing console shows the date that counts.

## 2. Three layouts

Mumbai (`ap-south-1`), on demand, 730 hours a month, from the [AWS price list](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/using-the-aws-price-list-bulk-api.html). Data transfer, logs, backups and taxes come on top.

| Layout | Parts | Month | $120 lasts |
|---|---|---:|---:|
| **A. One server** | `t4g.small` $8.18, 20 GB disk $1.82, IPv4 address $3.65 | **$13.65** | 8.8 months |
| A with a NAT server (§4) | A, plus a `t4g.micro` and its disk $4.82 | $18.47 | 6.5 months |
| B. Managed database | A with the NAT server, plus RDS `db.t4g.micro` with 20 GB $17.95 | $36.42 | 3.3 months |
| **C. Production** | Load balancer $17.45, two Fargate tasks $21.21, RDS $17.95, Valkey $11.68, NAT gateway and address $44.53 | $112.81 | 1.1 months |

**Recommendation: run A all the time, and C for a day.** C costs about $3.71 a day. A few measured days on it give the evidence, and A keeps the link alive. That leaves $9 to $38 of the credit after six months of A, depending on the NAT server.

Why not the alternatives:

- **App Runner** is [closed to new customers](https://docs.aws.amazon.com/decision-guides/latest/decision-guides/choosing-aws-container-service.html) since 30 April 2026. AWS points to ECS Express Mode, which brings a load balancer and its cost.
- **Lambda** ends after each request. Our server expires holds and prepares charts every second.
- **B** runs out of credit in month four.

## 3. Layout A

```mermaid
flowchart LR
  V[Visitor] -->|HTTPS| CF[CloudFront<br/>page and one-second cache]
  CF -->|private link| E
  subgraph VPC[VPC, Mumbai]
    subgraph E[One t4g.small]
      API[Go server] --> PG[(Postgres 18)]
      API --> RD[(Redis 7)]
    end
  end
  E --> RZ[Razorpay Test Mode]
  RZ -->|webhooks| CF
  E -->|backups| S3[(S3)]
```

- **CloudFront** gives an HTTPS address without buying a domain. It follows our `Cache-Control: max-age=1` if the cache policy's [minimum is 0 or 1 second](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/Expiration.html). Only `/api/runs/*/status`, `/api/runs/*/snapshot` and `/assets/*` are cached.
- **The server has no open ports.** CloudFront reaches it through a [VPC origin](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/private-content-vpc-origins.html), and its security group admits only that. There is no SSH; administration goes through Systems Manager.
- **Real visitor addresses need no new code.** CloudFront [appends the visitor to `X-Forwarded-For`](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/RequestAndResponseBehaviorCustomOrigin.html). With `TRUSTED_PROXIES` set to the VPC's network, our server takes the last address outside it. A made-up header does not help a bot.
- **Postgres and Redis run in containers** beside the server. One machine is one point of failure: if it dies, we restore from S3. That is acceptable for a demo, and the site must not claim more.

## 4. The first thing to try

VPC origins ask for a server in a **private subnet**, which has no way out to the internet. We must reach Razorpay, and Razorpay's API had no IPv6 address when checked, so the free IPv6 way out does not help.

| Try in this order | Extra a month |
|---|---:|
| 1. A server in a public subnet, with no inbound rule except CloudFront's. The documentation does not promise this works. | $0 |
| 2. A private subnet and a small NAT server | $4.82 |
| A NAT gateway | $40.88, too much for layout A |

An hour on a real account answers this. Do it before writing the rest.

## 5. Work before going live

**Build**

| # | Work | Done when |
|---|---|---|
| 1 | `Dockerfile` for ARM, built in CI | CI starts the image and gets `/healthz` |
| 2 | Terraform for network, server, CloudFront, S3 and permissions | `destroy` then `apply` brings the site back |
| 3 | Deploy from GitHub Actions with short-lived AWS credentials, no stored keys | A merge to `main` reaches the site; going back one version is one command |
| 4 | Secrets in SSM Parameter Store | None in Git, the image or the logs |
| 5 | Migrations as their own step before the new version starts (`docs/RAIL.md` §15) | A failed migration leaves the old version running |

**Keep it healthy**

| # | Work | Done when |
|---|---|---|
| 6 | Run a rush only while someone watches. Old rushes are kept | With no visitors, the disk does not grow over a week |
| 7 | Erase names, addresses and contact fields, also in raw webhooks, 30 days after the journey. Bookings stay | A test proves it, and the payment comparison still passes |
| 8 | Save fakepay's ledger. It is lost on restart, and live rushes need it | A restart in the middle of a rush loses no payment |
| 9 | Backups to S3 with point-in-time recovery, and a rehearsed restore | Restored from before a capture and before a refund; time and data loss written down |
| 10 | Alarms: double sale, unplaced payment, overdue money, site down, disk, memory | Each one is triggered once on purpose |
| 11 | Runbooks for Redis loss, webhooks off, failed refund, item in review, restore and new secrets | Someone else can follow them |
| 12 | Security review | No serious finding is open |

Until 6 and 8 are done, `/rush` plays the recording and `RUSH_BOTS` is 0.

## 6. Layout C, for measuring

```mermaid
flowchart LR
  V[Load machine] --> CF[CloudFront] --> LB[Load balancer, private]
  LB --> T1[Server] & T2[Server]
  T1 & T2 --> RDS[(RDS Postgres 18)]
  T1 & T2 --> VK[(ElastiCache Valkey)]
```

RDS supports Postgres 18 and [`btree_gist`](https://docs.aws.amazon.com/AmazonRDS/latest/PostgreSQLReleaseNotes/postgresql-extensions.html), which our main constraint needs.

It answers what a laptop could not:

1. Does the crowd test hold with a real Redis, a real CDN and two servers?
2. Is anything sold twice when a server is killed during the rush?
3. How long does losing Redis stop new bookings, and do payments go on?

Before the run:

- **Check two servers.** Every timed job runs in each server, and request limits are per server. Test both locally first.
- **Use fakepay, never Razorpay,** and read AWS's rules on load tests.
- **Start at 10,000 visitors** and stop if anything fails.
- Load machines run in AWS too. A `c7i-flex.large` is $0.085 an hour.
- Destroy it the same day. The results go to `docs/BENCHMARKS.md` as a new section; laptop numbers stay separate.

The simulated visitors come from a few addresses. The load tool names them in a header, which CloudFront will rightly not trust. The run needs a test-only way to do this that cannot be switched on for the public site.

## 7. Cost guards

- Budget alerts at $10, $20 and $60 before anything else is created.
- Stay on the Free plan at first: AWS says it [cannot charge you](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier-plans.html). It also limits services, so check that it allows VPC origins, ElastiCache and Fargate.
- Every resource is made by Terraform and tagged, so nothing is forgotten.
- Never leave a NAT gateway or load balancer running overnight.

## 8. Order of work

1. Account, budget alerts, and the test in §4.
2. Work 1 to 5, with the recorded rush: **the link is public.**
3. Work 6 to 12: live rushes, backups, alarms.
4. Layout C for a day: 10,000, then 100,000, then a million.
5. README with the link, the numbers and their limits.

## 9. Decisions for the owner

| Decision | Default |
|---|---|
| Free or Paid plan | **Free** (owner, 2026-12-25). Still needed: the date the account was opened. Set a reminder five months after it |
| After six months: pay about $14 to $19 a month, or let it end | Decide in month five |
| Terraform or CloudFormation | Terraform |
| A domain name | None; use the CloudFront address |
| Payments for visitors | Razorpay Test Mode, with a new test key |
