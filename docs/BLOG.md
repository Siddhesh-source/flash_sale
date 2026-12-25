# Blog plan

Five posts, written from real work on this project. `docs/CONTENT.md` holds the drafts and field notes; this file holds the **plan**, the **conventions** and the **process**.

## The five posts

Each post makes **one claim** and backs it with evidence from this repo. Each stands alone.

| # | Title (working) | The one claim | Reader takes away | Evidence we have | Status |
|---|---|---|---|---|---|
| 1 | **One berth, two passengers** | Let the database refuse the impossible, and the code can be simple. | Exclusion constraints, checks at commit, one lock per run | `docs/RAIL.md` §6, lock probes, the refused double sale | Ready to draft |
| 2 | **A million people in a queue that stores nothing** | Waiting can cost the same for ten thousand people and for a million. | Signed tickets, a draw anyone can check, one public status | Three crowd runs in `docs/BENCHMARKS.md` | Ready to draft |
| 3 | **Your payment arrived. Your berth did not wait.** | Money needs one place where it is decided, whatever order the news comes in. | Idempotent settlement, saved webhooks, comparing with the provider | All event orders, fault tests | Ready to draft |
| 4 | **Can your tests fail?** | A test that has never failed proves nothing. | Remove each guard and expect red | `cmd/guards`, and the weak test it found | Ready to draft |
| 5 | **A fair draw is not a fair sale** | Fairness in the queue is lost in the last ten milliseconds. | Bot limits, and where they stop working | Bot shares before and after the pause | Ready to draft |

**Publishing order:** 1 and 2 with the landing page, then 3, 4 and 5.

**The first plan** had five posts about the flash-sale engine, which has been removed. Their drafts stay in `docs/CONTENT.md`. "Seven ways my flash sale oversold" is still true as a story about an audit, and can become a sixth post.

## Conventions

These are drawn from established technical-writing guidance: Google's developer documentation style guide ([highlights](https://developers.google.com/style/highlights), [images and alt text](https://developers.google.com/style/images)), the AWS Builder Center guide to [compelling technical blogs](https://builder.aws.com/content/3LKQ6wBD6IxjcnWmr4NZEL0MZFx/how-to-write-compelling-technical-blogs), and recurring advice in [freeCodeCamp](https://www.freecodecamp.org/news/how-to-write-a-great-technical-blog-post-414c414b67f6/) and [The New Stack](https://thenewstack.io/writing-for-software-engineers-read-me-first/) on engineering posts.

### Structure: every post uses this shape

1. **Title as a claim or a concrete question.** "Seven ways my flash sale oversold", not "Thoughts on inventory systems".
2. **Hook (1–2 paragraphs):** the problem in its sharpest form, with stakes. *Write it last.*
3. **TL;DR (3 bullets):** the answer up front, for readers who stop here.
4. **Context:** the setup a reader needs and nothing more. Engineering is about trade-offs, so state the constraints.
5. **The journey:** one section per step, **including dead ends**. Each section has a subheading that says what it shows.
6. **Evidence:** a number, a test or a diagram for every claim.
7. **Trade-offs and limits:** what this design costs and when *not* to use it.
8. **Takeaways:** 3–5 lessons the reader can apply elsewhere.
9. **Links:** the repo, the exact commit or test, and the previous and next post.

### Style

- **Plain words, short sentences, active voice,** addressing the reader as "you". One idea per paragraph.
- **Concrete over abstract:** "two requests both read `status = reserved`", not "a consistency anomaly occurred".
- **Define every term on first use** (linearizable, idempotent, hash tag). Assume a smart reader who wasn't in the room.
- **Show the smallest code that makes the point,** usually 5–20 lines, with a comment on the key line. Link to the full file at a commit hash.
- **Numbers come with their conditions:** hardware, versions and a link to `docs/BENCHMARKS.md`. No number without a source.
- **Honesty is the hook:** say what was wrong, including your own mistakes. Post 4 is built on a weak test of our own.
- **Length:** 1,200–2,000 words, or about 8–10 minutes of reading. Split rather than pad.

### Diagrams

- **One diagram per major idea,** placed *before* the prose that walks through it. Introduce it in the text ("The diagram below shows…").
- **Mermaid** in Markdown (renders on GitHub, dev.to and Hashnode); export to SVG for platforms that don't render it.
- **Alt text** describes the diagram's *point* in under 155 characters; the full explanation lives in the body text, not in the alt text or caption.
- **Diagram types we use:** sequence diagrams for races and write ordering; state diagrams for the lifecycle; flowcharts for decisions; charts (PNG from benchmark data) for numbers.
- **Race conditions are shown as two-lane timelines,** so the interleaving is visible at a glance.

## Process

```mermaid
flowchart LR
    A[Phase work] --> B[Field note<br/>in CONTENT.md]
    B --> C[Draft<br/>when phase set is done]
    C --> D[Self-review<br/>checklist below]
    D --> E[Peer read<br/>one person]
    E --> F[Publish<br/>+ cross-post]
    F --> G[Link from README<br/>+ update Status here]
```

1. **Field notes, during the work:** at the end of every phase, add a note under the matching post in `docs/CONTENT.md`: what happened, what surprised you, the numbers, a diagram idea. Ten minutes while it's fresh saves hours later.
2. **Draft** once the post's phases are done, in `docs/CONTENT.md`, following the structure above.
3. **Self-review** with the checklist below. Read it aloud once; it catches clumsy sentences.
4. **Peer read:** one person, one question: "Where did you get lost?"
5. **Publish** on your own site or Hashnode as the canonical copy, then cross-post to dev.to and LinkedIn with a canonical URL. Link each post from the README.
6. **Update the Status column** above.

### Review checklist

- [ ] The title states the claim, and the TL;DR answers it.
- [ ] Every claim has a number, test, diagram or link.
- [ ] Every number links to `docs/BENCHMARKS.md` and states its conditions.
- [ ] Every new term is defined on first use.
- [ ] Code snippets are under 20 lines, and the key line is commented.
- [ ] Diagrams are introduced in the text and have alt text under 155 characters.
- [ ] Trade-offs and limits are stated honestly.
- [ ] Takeaways apply beyond this project.
- [ ] It's under 2,000 words, or split.
- [ ] Every repo link points at a commit hash, so it never breaks.
