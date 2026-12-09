---
name: spec-authoring
description: Write or review a lean-go proof contract (expected statements and proofs) so that the checked theorems say something useful about the Lean function. Use before adding or changing files under a proof/ directory or a proof-contract.json.
---

# Writing lean-go proof contracts

`lean-go check-proofs` shows that each theorem proves its expected statement
with the Lean kernel. It does not show that the statement is the one you need.
The statement is the part a human reviews, so it has to be easy to review and
hard to get trivially right. The rules for contracts are in
[docs/proof-contracts.md](../../docs/proof-contracts.md); this skill is about
writing good ones.

## Layout

- `source/` holds the runtime Lean code that is extracted.
- `proof/<Module>Contract.lean` holds the expected statements: each one a
  `def name : Prop := ...` with no universe parameters.
- `proof/<Module>Proofs.lean` holds the theorems.
- `proof-contract.json` maps each theorem to its expected statement.

See [examples/proofs/clamp](../../examples/proofs/clamp) for a complete
project.

## Write the statement before the proof

1. Start from the requirement in words (a comment above the `def`), for
   example "the result never exceeds the limit".
2. Write the statement from the requirement, not from the implementation.
   Do not copy the function body into the statement: `clamp v l = if v ≤ l
   then v else l` only restates the code. Prefer properties a reviewer can
   check against the requirement: bounds, round trips (`decode (encode x) =
   some x`), exact acceptance conditions, agreement with an independent
   reference definition written differently.
3. Quantify over all inputs (`∀ (value limit : UInt64), ...`). Check that
   hypotheses can be satisfied; a statement with impossible hypotheses is
   true and says nothing.
4. Prefer several small statements over one large conjunction, so each can be
   reviewed alone.

## Proofs

- Proofs are untrusted for logic; any tactic is fine. `sorry`,
  `native_decide`, `bv_decide` and declared axioms are rejected: only
  `propext`, `Classical.choice` and `Quot.sound` are allowed.
- Do not use the Lean module system (a `module` header) in proof, contract or
  runtime files; the checker refuses it.
- Proof-only helpers (lemmas about `Nat`, bit vectors) belong in `proof/`,
  not in `source/`, so they do not enter the generated runtime.

## Check

```sh
lean-go check-proofs --contract proof-contract.json \
  --manifest <package>/manifest.json --output proof-evidence.json
```

Then read the `statement` of each claim in the evidence: it is the term the
kernel checked, with every name in full. If it differs from what the contract
file seems to say (shadowed names, custom notation or instances), fix the
contract. To also require translation validation of the same IR, add
`--require-validation <report> --revalidate`
([details](../../docs/cli.md#require-the-validation-report)).

## Review checklist

- Each expected statement has a requirement in words above it.
- No statement restates the function body.
- Hypotheses are satisfiable.
- Evidence axioms are a subset of the three allowed ones.
- Generated files and evidence were regenerated, not edited.
