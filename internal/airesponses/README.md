# Private inference client

The CMS uses translation and summary. The extractor uses recognition and
classification. Isolated evaluations require evaluation or translation-eval
with an exact revision. Never retry a request after a lost response. Keep
the request ID for reconciliation and store receipt metadata with the
corresponding CMS action. Never persist source text in audit metadata.
See [release gates](../../infra/README.md#private-inference-release).
