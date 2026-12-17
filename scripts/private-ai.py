"""Validate reviewed routing metadata, never credentials or a provider URL."""
from pathlib import Path
import json
import re
import os
import sys

def validate(cfg):
    if set(cfg) != {"enabled", "assistantEnabled", "pdfEnabled", "origin", "cms", "assistant", "pdf"} or any(type(cfg[k]) is not bool for k in ("enabled","assistantEnabled","pdfEnabled")):
        raise ValueError("invalid private AI bindings")
    if not cfg["enabled"] and not cfg["assistantEnabled"] and not cfg["pdfEnabled"] and all(cfg[k] == "" for k in ("origin", "cms", "assistant", "pdf")):
        return "false"
    if not re.fullmatch(r"https://hhc-ai-api\.internal\.[a-z0-9-]+\.[a-z0-9-]+\.azurecontainerapps\.io", cfg["origin"]):
        raise ValueError("invalid private origin")
    if not all(re.fullmatch(r"[a-f0-9]{32}", cfg[k]) for k in ("cms", "assistant", "pdf")):
        raise ValueError("missing pinned versions")
    return "true" if cfg["enabled"] else "false"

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
    elif sys.argv[1:] == ["--pdf"]:
        validate(cfg)
        print("true" if cfg["pdfEnabled"] else "false")
    elif len(sys.argv) == 1:
        print(validate(cfg))
    else:
        raise SystemExit(2)
