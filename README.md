# cross-platform-research

A research and learning repository exploring how to build apps that share code across
iOS, Android, Web and their servers, and how to validate that shared code headlessly,
including by AI agents.

We're developing this in the open, from the first commit, to share the ideas and
learnings with the wider industry as they happen.

## Project status

**This is a research project, not a product.**

- This is not an officially supported Instacart product and comes with no commitment to
  ongoing maintenance. Fixes and improvements are made on a best-effort basis, and the
  repository may be archived in the future.
- There are no releases and no backward-compatibility guarantees. Anything here may
  change or disappear.
- It's licensed under Apache 2.0, so you're welcome to fork it or lift pieces into your
  own projects if you find them useful.

## What we're exploring

Most multi-platform apps either duplicate their logic per platform or pick a single
cross-platform UI framework. This project explores a middle path:

- **A shared core.** App logic and state live in one core shared by native clients
  (SwiftUI, Jetpack Compose, React/React Native) and their servers.
- **Headless validation.** The core can be driven and tested without any UI, so the
  same test suite can validate every client and the server together. That also makes it
  a natural surface for AI agents to drive and test an app.
- **Deterministic behavior.** A deterministic core makes it possible to record a session
  and replay it exactly, which helps with testing, debugging and comparing
  implementations.

## Prior art

There's a lot of good prior work in this space, and part of this project is studying it,
borrowing what works and understanding the trade-offs. Some of what we'll be looking at:

- **[Reflex](https://shopify.engineering/reflex)** (Shopify): a headless, testable app
  core, implemented separately per platform.
- **[Kotlin Multiplatform](https://kotlinlang.org/docs/multiplatform.html)**: shared
  Kotlin business logic across Android, iOS, web and server, with native UIs on top.
- **[Flutter](https://flutter.dev)**: a single codebase and UI toolkit rendering across
  mobile, web and desktop.
- **[React Native](https://reactnative.dev)**: JavaScript/TypeScript app logic driving
  native UI components on iOS and Android, alongside React on the web.

This list will grow as the research goes on.

## What will be in here

The repository starts with just this README and will grow over time. Expect:

- **Sample apps**: small, generic apps that exercise the ideas end to end, for example a
  todo app, a counter/timer and an SSH client.
- **Framework pieces**: whatever turns out to be shared between the samples, such as UI
  bridges, client/server communication, headless and agent testing support, and build
  tooling.

Some of the components and tools developed here will end up with their own names. As
pieces prove their value, we expect they may be extracted into their own repositories,
with their own release and compatibility policies.

## Feedback

Ideas, questions and discussion are welcome. Open an issue. This is a small research
project, so replies may take a while.

Progress will be slow and uneven: long quiet stretches, then bursts of change. When the
research points in a new direction, large parts of the code may be rewritten at once.

## Current maintainer

Walter Cacau ([@waltercacau](https://github.com/waltercacau))

## License

[Apache License 2.0](LICENSE)
