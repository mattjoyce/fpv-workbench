# Before

- 2026-12-16 [sol] Hickey asks which values describe this run. Read logs are evidence, pack membership is a derived value, and held arms are prior claims. Carry only evidence absent from this run. Mark a total incomplete when carried arms lack current measurements.
- 2026-12-16 [sol] Armstrong asks where a partial failure leaves state. Proposal files are immutable input to the submitter. Each accepted batch persists separately. Refusal must identify the accepted batches so a caller can recover without assuming rollback.
- 2026-12-16 [sol] Helland asks what the snapshot means across requests. The header binds a proposal to W and every line binds an identity to its previous hash. A session guard must also catch new identities written since W, including facts absent from the file.
- 2026-12-16 [sol] Kleppmann asks who can enforce the precondition atomically. Only Anam can close the read then POST race. Inspect its read contract before choosing the watermark comparison. Request a server precondition in a separate document. The approval digest binds bytes and remains a tripwire, not evidence of human consent.
