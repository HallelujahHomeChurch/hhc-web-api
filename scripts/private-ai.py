"""Validate reviewed routing metadata, never credentials or a provider URL."""
from pathlib import Path
import json
import re
import os
import sys

def validate(cfg):
    if set(cfg) != {"enabled", "assistantEnabled", "assistantLimits", "pdfEnabled", "origin", "cms", "assistant", "pdf"} or any(type(cfg[k]) is not bool for k in ("enabled","assistantEnabled","pdfEnabled")):
        raise ValueError("invalid private AI bindings")
    limits = cfg["assistantLimits"]
    if not isinstance(limits, dict) or set(limits) != {"perMinute", "perDay", "monthly"}:
        raise ValueError("invalid assistant limits")
    minimum = 1 if cfg["assistantEnabled"] else 0
    if any(type(value) is not int or not minimum <= value <= 2**31 - 1 for value in limits.values()):
        raise ValueError("invalid assistant limit value")
    if not cfg["enabled"] and not cfg["assistantEnabled"] and not cfg["pdfEnabled"] and all(cfg[k] == "" for k in ("origin", "cms", "assistant", "pdf")):
        return "false"
    if not re.fullmatch(r"https://hhc-ai-api\.internal\.[a-z0-9-]+\.[a-z0-9-]+\.azurecontainerapps\.io", cfg["origin"]):
        raise ValueError("invalid private origin")
    if not all(re.fullmatch(r"[a-f0-9]{32}", cfg[k]) for k in ("cms", "assistant", "pdf")):
        raise ValueError("missing pinned versions")
    return "true" if cfg["enabled"] else "false"

def route(env):
    fields = {}
    for item in env:
        key = item["name"]
        if not key.startswith(("HHC_AI_", "AZURE_OPENAI_", "STAFF_ASSISTANT_")):
            continue
        if key in fields:
            raise ValueError("duplicate AI routing field")
        if key.endswith(("_KEY", "_TOKEN")):
            if not item.get("secretRef") or item.get("value"):
                raise ValueError("invalid AI reference")
            fields[key] = item["secretRef"]
        else:
            if item.get("secretRef"):
                raise ValueError("AI settings must use literal values")
            fields[key] = item.get("value")
    return fields

def expected_route(cfg, azure, pdf):
    validate(cfg)
    fields = {}
    if cfg["pdfEnabled" if pdf else "enabled"]:
        fields["HHC_AI_URL"] = cfg["origin"]
        if pdf:
            fields["HHC_AI_PDF_TOKEN"] = "ai-pdf-token"
        else:
            fields["HHC_AI_CMS_TOKEN"] = "ai-cms-token"
    elif azure.get("AZURE_OPENAI_ENDPOINT"):
        for key in ("AZURE_OPENAI_ENDPOINT","AZURE_OPENAI_DEPLOYMENT","AZURE_OPENAI_RAI_POLICY"):
            fields[key] = azure[key]
        fields["AZURE_OPENAI_API_KEY"] = "azure-openai-api-key"
    if not pdf and cfg["assistantEnabled"]:
        fields["HHC_AI_ASSISTANT_URL"] = cfg["origin"]
        fields["HHC_AI_ASSISTANT_TOKEN"] = "ai-assistant-token"
        fields["STAFF_ASSISTANT_ENABLED"] = "true"
        fields["STAFF_ASSISTANT_CONSOLE_ENABLED"] = "true"
        fields["STAFF_ASSISTANT_PER_MINUTE"] = str(cfg["assistantLimits"]["perMinute"])
        fields["STAFF_ASSISTANT_PER_DAY"] = str(cfg["assistantLimits"]["perDay"])
        fields["STAFF_ASSISTANT_MONTHLY_LIMIT"] = str(cfg["assistantLimits"]["monthly"])
    return fields

def checked_route(env, azure):
    fields = route(env)
    # The runtime manifest retains a non-secret deployment name for rollback.
    # It is not a provider connection. Never drop endpoints, policies or keys.
    key = "AZURE_OPENAI_DEPLOYMENT"
    if "HHC_AI_URL" in fields and key in fields:
        entry = next(item for item in env if item["name"] == key)
        if not fields[key] or fields[key] != azure.get(key) or entry.get("secretRef"):
            raise ValueError("unexpected private route deployment metadata")
        del fields[key]
    return fields

def pdf_route_changed(cfg, env, azure=None):
    previous = checked_route(env, azure or {})
    if "HHC_AI_URL" in previous or "HHC_AI_PDF_TOKEN" in previous:
        if previous.get("HHC_AI_PDF_TOKEN") != "ai-pdf-token" or len(previous) != 2:
            raise ValueError("invalid prior PDF route")
        validate(dict(cfg, origin=previous["HHC_AI_URL"]))
    elif previous:
        if (previous.get("AZURE_OPENAI_API_KEY") != "azure-openai-api-key"
                or not str(previous.get("AZURE_OPENAI_ENDPOINT", "")).startswith("https://")
                or not previous.get("AZURE_OPENAI_DEPLOYMENT")
                or not previous.get("AZURE_OPENAI_RAI_POLICY") or len(previous) != 4):
            raise ValueError("invalid prior Azure route")
    elif (azure or {}).get("BULLETIN_LLM_EXTRACTION_ENABLED") == "true":
        raise ValueError("stage a PDF route with LLM extraction disabled before activation")
    return previous != expected_route(cfg, azure or {}, True)

def verify_api(cfg, env, azure):
    flags = [v.get("value") for v in env if v["name"] == "BULLETIN_LLM_EXTRACTION_ENABLED"]
    if flags != [azure["BULLETIN_LLM_EXTRACTION_ENABLED"]] or checked_route(env, azure) != expected_route(cfg, azure, False):
        raise ValueError("unexpected CMS model activation")

def check_catalog(cfg, slots, vault, runtime, azure, pdf=False):
    validate(cfg)
    allowed = {}
    if cfg["cms"]:
        for key in (("pdf",) if pdf else ("cms","assistant")):
            allowed[f"ai-{key}-token"] = f"https://{vault}.vault.azure.net/secrets/hhc-ai-api-{key}-token/{cfg[key]}"
    if azure:
        allowed["azure-openai-api-key"] = f"https://{runtime}.vault.azure.net/secrets/hhc-web-azure-openai-api-key"
    for slot in slots:
        name = slot["name"]
        if name in ("ai-cms-token","ai-assistant-token","ai-pdf-token","azure-openai-api-key"):
            if name not in allowed or slot.get("url") != allowed.pop(name):
                raise ValueError("cannot remove or rotate a predecessor binding")

if __name__ == "__main__":
    cfg = json.loads((Path(__file__).resolve().parents[1] / "infra/private-ai.json").read_text())
    if sys.argv[1:] in (["--predecessor"],["--pdf-predecessor"]):
        check_catalog(cfg, json.load(sys.stdin), os.environ["LEGACY_KEY_VAULT_NAME"],
                      os.environ["RUNTIME_KEY_VAULT_NAME"], bool(os.getenv("AZURE_OPENAI_ENDPOINT") and os.getenv("AZURE_OPENAI_DEPLOYMENT")), pdf=sys.argv[1]=="--pdf-predecessor")
    elif sys.argv[1:] == ["--pdf-route-changed"]:
        print("true" if pdf_route_changed(cfg, json.load(sys.stdin), os.environ) else "false")
    elif sys.argv[1:] == ["--verify-api"]:
        verify_api(cfg, json.load(sys.stdin), os.environ)
    elif sys.argv[1:] == ["--pdf"]:
        validate(cfg)
        print("true" if cfg["pdfEnabled"] else "false")
    elif len(sys.argv) == 1:
        print(validate(cfg))
    else:
        raise SystemExit(2)
