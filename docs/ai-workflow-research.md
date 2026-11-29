# AI workflow research notes

This document collects background, references, and candidate ideas for improving Herald’s AI-assisted development workflow. It is non-normative: it does not describe current practice or give instructions to agents. Follow [`CLAUDE.md`](../CLAUDE.md) and [`docs/ai-workflow.md`](./ai-workflow.md) for the current workflow. An idea becomes guidance only after it is explicitly accepted and incorporated into the relevant canonical document.

## Ideas for improvement
Ideas for how to improve the AI workflow, either as takeaways from own work, or from the trailblazers out there.
- Write out a separate "AI development manifesto" for humans and agents alike. It should contain timeless rules which hold true for AI-driven development no matter what model or workflow is used at any given time. Some candidate rules are; 
    1) Keep the instructions for the AI as lean as possible, including [a minimal set of skills](https://kirahowe.com/2026/oct/20/enjoying-software-engineering-in-the-age-of-ai) and a short CLAUDE.md.
    2) Instead, build out [deterministic guardrails](https://mayhul.com/posts/state-of-engineering-2026/), including hooks, make commands and templates.
    3) Be (very!) wary of scope creep "[sure, why not?](https://drippa.ai/writing/sure-why-not-driven-development)" development.
    4) Resist the urge to initiate underspecified tasks. "[AI simply sends teams further in the wrong direction when alignment is missing](https://drippa.ai/writing/sure-why-not-driven-development)."
    5) If the task is underspecified, or if in doubt, prototype, and do it explicitly and crudely. Rebuild and "promote" to production standards later.
- Try out "Concept" spec + seams instead of traditional specs. Concepts are like specs, only more flexible and AI-friendly as they are only partly created up front. GitHub callouts (e.g. `[!AGENTS]`) are used to enrich high-level handwritten concepts with AI findings. Seams would be about deterministically defining more "contracts" at the edges and being explicit about them, referencing them from the concept docs. The idea of concept + seams + e2e/invariant/behaviour (conformance) tests is described fully in this [article](https://chats.withcaer.com/p/engineering-with-concept-art).
- A spec expert working on the AI-driven implementation of EU health regulations mentioned that specs spanning different media types (text, diagrams, test data vectors) helped the AI translate them into better code. Experiment with visual documentation in our specs.
- Label PRs by risk or "blast radius" and allow low risk PRs to merge with human review.
- Keep PRs to exactly one explicit decision each: https://kirahowe.com/2026/oct/20/enjoying-software-engineering-in-the-age-of-ai
- Implement conformance test suite in a different programming language than the product suite (or use [depguard](https://github.com/OpenPeeDeeP/depguard) with golangci-lint), preventing implementation details from leaking into the tests
- Use the pstack [statechart](https://github.com/cursor/plugins/blob/main/pstack/skills/statechart/SKILL.md) skill in PRs where a statechart makes the change easier for the human to review. Source: [this talk](https://www.youtube.com/watch?v=O_zcc6Xl12g).
- Write lint error messages that point to fixing the root cause, for the cases where an agent tries to justify a workaround with a code comment. Source: [this talk](https://www.youtube.com/watch?v=O_zcc6Xl12g).
- Try pstack's [create-verification-skill](https://github.com/cursor/plugins/blob/main/pstack/skills/create-verification-skill/SKILL.md) to build a verification skill: it checks whether a PR proves it does what it says, and adds the tests that would prove it where they are missing. Source: [this talk](https://www.youtube.com/watch?v=O_zcc6Xl12g).
- Look into pstack's [create-formal-verification-skill](https://github.com/cursor/plugins/blob/main/pstack/skills/create-formal-verification-skill/SKILL.md). Source: [this talk](https://www.youtube.com/watch?v=O_zcc6Xl12g).
