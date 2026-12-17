"""Validate reviewed routing metadata, never credentials or a provider URL."""
from pathlib import Path
import json
import re

def validate(cfg):
    if set(cfg) != {"enabled", "origin", "cms", "assistant", "pdf"} or type(cfg["enabled"]) is not bool:
        raise ValueError("invalid private AI bindings")
    if not cfg["enabled"]:
        if any(cfg[k] != "" for k in ("origin", "cms", "assistant", "pdf")):
            raise ValueError("partial AI settings")
        return "false"
    if not re.fullmatch(r"https://hhc-ai-api\.internal\.[a-z0-9-]+\.[a-z0-9-]+\.azurecontainerapps\.io", cfg["origin"]):
        raise ValueError("invalid private origin")
    if not all(re.fullmatch(r"[a-f0-9]{32}", cfg[k]) for k in ("cms", "assistant", "pdf")):
        raise ValueError("missing pinned versions")
    return "true"

if __name__ == "__main__":
    print(validate(json.loads((Path(__file__).resolve().parents[1] / "infra/private-ai.json").read_text())))
