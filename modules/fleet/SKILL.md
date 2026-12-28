---
name: fleet
description: Find which AI agents exist and can run, how each one runs, whether it answers, what it did and costs, and who works now. Use when asked which agent to give work to, whether an agent works, how busy or close to its limits agents are, or what agents are installed on this machine.
license: MIT
---

# Fleet — agent capability
> One capability: the agent registry and its views; agents run only through the worker module.

1. Look: `kombinat module run fleet -- --json agents` (add `--all` for those that cannot run here), `-- --json show NAME` (the exact command, tier and access). Only `shares_prompts: false` means that prompts stay with the agent's own provider; `true` or no such key: assume a third party keeps them, and send nothing private.
2. Choose: `-- --json meter` (pools `ok`, `low` or `out`, with why; `out` for a usage window means the rest is kept for the human until the reset time, and `unknown` is not free) and `-- --json now` (running, queued and stamp-waiting jobs per agent); prefer an `ok` pool and an idle agent with the lowest tier that can do the work.
3. Check: `-- --json probe NAME` queues a one-word question through the worker; `-- --json probes` gives the verdict (`ready`, `answered`, `failed`, `cancelled`, `pending`). `probe NAME --write` or `--network` asks instead whether it can write a file or make a request to this machine: `yes`, `no` or `unknown` with the reason (`unknown` is not `no`). Each probe is a job that costs allowance, and one of a full-access agent waits for the human's stamp: look at `probes` and `stats` first.
4. History: `-- --json stats [--days N]`: jobs, success rate and mean time per agent.
5. Hand work over with the worker module (`worker enqueue AGENT ...`), never by running an agent's command yourself.
6. Boundaries: `ASSERTIONS.md`. You cannot add or change agents, and `scan --write` or `--clear` is refused to you (exit 7): ask the human.
