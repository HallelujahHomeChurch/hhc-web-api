# Responses routing

## Private inference (opt-in)

Use HHC_AI_URL (the private HTTPS origin without a path) and independent service credentials. HHC_AI_CMS_TOKEN authorizes translation and summary. HHC_AI_ASSISTANT_TOKEN authorizes assistant suggestions. HHC_AI_PDF_TOKEN belongs only on the extractor for recognition (including verification, repair and updates) and classification. The application keeps the original assistant access controls, flags and attempt limits. The server owns model choice, a single provider key, the proxy and any Azure retry. The batch evaluation CLI is excluded.

In this mode remove direct provider secrets, endpoints and primary overrides from the workload. Use reviewed secret references only. The client makes a single POST /priv/v1/{workload}/responses with a fresh request ID. Missing private credentials disable the affected optional feature, and required recognition fails closed. Mixed modes in one process are unsupported. Private recognition opts into terra-v2 for rolling OpenAI Terra, with a pinned Azure fallback. Offline evaluation requires the exact revision. Verify the recognition route, regional handling, permission and cost before activation. For rollback restore the full previous reviewed configuration, including direct credentials and removal of private variables. Do not silently fall back to direct credentials on errors.

## Previous standalone mode (no private variables)


Azure remains the default for translation, summaries and bulletin processing. No automatic provider discovery is performed. An explicit primary model opts **only that workload** into sending its existing payload to OpenAI through a CONNECT proxy. Treat this as a data processing change. Review content permissions, retention, geography, account data-sharing settings, rate limits, cost and model compatibility separately before activation. The Azure policy header applies only to Azure. Do not enable direct processing for restricted documents without approval.

| Workload | Primary model variable | Azure fallback |
| --- | --- | --- |
| Staff translation previews | CMS_OPENAI_TRANSLATION_MODEL | Existing content deployment |
| News summaries | CMS_OPENAI_SUMMARY_MODEL | Existing content deployment |
| Optional bulletin section classification | CMS_OPENAI_CLASSIFICATION_MODEL | Existing classifier deployment |
| PDF recognition, independent verification, repair and update planning | CMS_OPENAI_RECOGNITION_MODEL | Existing versioned recognition deployment |
| Registration task suggestions | CMS_OPENAI_ASSISTANT_MODEL | Dedicated assistant configuration |

- The first four use CMS_OPENAI_API_KEY and CMS_OPENAI_PROXY_URL. Suggestions require separate STAFF_ASSISTANT_OPENAI_API_KEY and STAFF_ASSISTANT_OPENAI_PROXY_URL. Use secret references and a proxy origin with no credentials, path, query or fragment. Direct inference is pinned to the OpenAI Responses endpoint. The proxy is not an API base URL. No ambient OpenAI environment settings are inherited.
- The PDF primary must be the exact revision derived from RecognitionModelName and AzureRecognitionModelVersion, with image input and structured output support. Check its availability on the OpenAI project before opting in. Keep Azure-only if the revision is unavailable. The existing evidence deployment is the protocol target. When tracing is active, per-attempt span events identify the actual provider, HTTP status and usage. Quota rejections are transport attempts, separate from model verification passes.
- A 429 with a recognized credit or enforced spend/usage exhaustion code permits exactly one Azure attempt in the same request deadline. Ordinary throttling, bad credentials, connectivity problems, refusals, unknown errors and ambiguous outcomes do not. Each new request starts with the primary again, allowing automatic recovery after replenishment. SDK retries are disabled. Set an enforced spending limit and review auto-recharge. Complimentary tokens with paid overages cannot be bounded by this mechanism.
- Disable a primary by clearing just its model setting. Revert using the normal reviewed deployment workflow. Never reuse production payloads in tests. Batch evaluation remains explicitly Azure-only. No embedding indexes, local text conversion, rasterization, deterministic validation or publishing logic are switched.

## Registration

STAFF_ASSISTANT_ENABLED and STAFF_ASSISTANT_REGISTRATION_ENABLED must both be true. Configure STAFF_ASSISTANT_AZURE_ENDPOINT, STAFF_ASSISTANT_AZURE_DEPLOYMENT, STAFF_ASSISTANT_AZURE_API_KEY, STAFF_ASSISTANT_AZURE_POLICY separately from translation. Require positive STAFF_ASSISTANT_PER_MINUTE and STAFF_ASSISTANT_PER_DAY per actor, and STAFF_ASSISTANT_MONTHLY_LIMIT across actors. Atomic UTC attempt counters are shared across replicas with isolated scopes. Missing configuration disables suggestions.

POST /api/admin/staff-assistant/registration/suggest requires trusted Gateway user identity and ai:webui:admin. The body is a JSON array of 1–16 approved term codes, at most 512 bytes. Send no free text, user data, event identifiers, totals or roster. The result is a single v1 read-only suggestion inside the standard response envelope. Native authorization is still required on confirmation. A failed suggestion must leave the manual workflow usable. The endpoint has a six-second processing deadline. Gateway, permissions, generated clients and UI mounting must be delivered separately.

## Console assistant

Enable STAFF_ASSISTANT_ENABLED and STAFF_ASSISTANT_CONSOLE_ENABLED with the dedicated assistant configuration above. This does not require or enable registration. Both entry points share the same attempt limits when enabled. The only new edge operation is POST /api/admin/staff-assistant/suggest (human staff with ai:webui:admin). One topic plus approved task cues, at most twelve unique codes. No free text, permissions, IDs or data. The answer is a versioned task code, never executable arguments. Resolve it in the client against current capabilities and require confirmation before using existing read-only clients. No downstream business access is granted by the assistant. Turn off the console flag to disable remote suggestions independently.

## Private inference

When HHC_AI_URL is set, translation and summary require HHC_AI_CMS_TOKEN,
assistant suggestions require HHC_AI_ASSISTANT_TOKEN and extraction requires
HHC_AI_PDF_TOKEN. The direct configuration above applies only before cutover.
The standalone bulletin-eval command always requires the private origin,
HHC_AI_EVAL_TOKEN and HHC_AI_EVAL_MODEL (exact model revision). Run it on
the private network with the evaluation identity. Never attach that identity
to the CMS or extractor. Missing configuration fails closed.
