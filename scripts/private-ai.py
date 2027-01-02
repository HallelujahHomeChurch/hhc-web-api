#!/usr/bin/env python3
"""Validate reviewed inference references, without credentials or model selection."""
import hashlib
import json
import os
from pathlib import Path
import re
import sys

CMS = ("translation", "summary")
PDF = ("recognition", "classification")
ORIGIN_SHA256 = "fb5dcf1d2e6c833f5516c17283a32dff5b0e78bb5f6a42013b20522f2632cd46"
FILE = Path(__file__).resolve().parents[1] / "infra/private-ai.json"


def validate(cfg, required=True):
    if set(cfg) != {"origin", *CMS, *PDF} or not all(isinstance(v, str) for v in cfg.values()):
        raise ValueError("invalid private inference manifest")
    if hashlib.sha256(cfg["origin"].encode()).hexdigest() != ORIGIN_SHA256:
        raise ValueError("unapproved private origin")
    versions = [cfg[k] for k in CMS + PDF]
    if not required and not any(versions):
        return False
    if len(set(versions)) != 4 or not all(re.fullmatch("[a-f0-9]{32}", v) for v in versions):
        raise ValueError("four independent reviewed secret versions are required before release")
    return True


def route(env):
    fields = {}
    for item in env:
        key = item["name"]
        ref = item.get("secretRef") or ""
        if not key.startswith(("HHC_AI_", "CMS_OPENAI_", "AZURE_OPENAI_", "STAFF_ASSISTANT_")):
            if ref.startswith("ai-") or ref == "azure-openai-api-key":
                raise ValueError("misplaced inference credential")
            continue
        if key in fields or (key.endswith("_TOKEN") and (not ref or item.get("value"))) or (not key.endswith("_TOKEN") and ref):
            raise ValueError("invalid routing field")
        fields[key] = ref or item.get("value")
    return fields


def expected_route(cfg, pdf):
    validate(cfg)
    return {"HHC_AI_URL": cfg["origin"], **{
        "HHC_AI_" + k.upper() + "_TOKEN": "ai-" + k + "-token" for k in (PDF if pdf else CMS)
    }}


def check_route(cfg, env, pdf=False):
    actual = route(env)
    if actual and actual != expected_route(cfg, pdf):
        raise ValueError("unexpected inference route")
    if not actual and any(e["name"] == ("BULLETIN_LLM_EXTRACTION_ENABLED" if pdf else "CMS_TRANSLATION_ENABLED")
                          and e.get("value") == "true" for e in env):
        raise ValueError("enabled feature lacks its bindings")
    return bool(actual)


def verify_api(cfg, env, flags):
    if not check_route(cfg, env) or [e.get("value") for e in env if e["name"] == "BULLETIN_LLM_EXTRACTION_ENABLED"] != [flags["BULLETIN_LLM_EXTRACTION_ENABLED"]]:
        raise ValueError("unexpected CMS activation")


def check_catalog(cfg, slots, vault, pdf=False):
    validate(cfg)
    allowed = {f"ai-{k}-token": f"https://{vault}.vault.azure.net/secrets/hhc-ai-{k}-token/{cfg[k]}"
               for k in (PDF if pdf else CMS)}
    for slot in slots:
        name, url = slot["name"], slot.get("url") or slot.get("keyVaultUrl") or ""
        if name.startswith("ai-") or "openai" in name or "/secrets/hhc-ai-" in url or "openai" in url:
            if name not in allowed or url != allowed.pop(name) or slot.get("value"):
                raise ValueError("unapproved predecessor binding")
    if allowed:
        raise ValueError("missing predecessor binding")


def check_identity(cfg, slots, identity, pdf=False):
    from deployment_config import required, resource_scope
    check_catalog(cfg, slots, required("LEGACY_KEY_VAULT_NAME"), pdf)
    provider = "/providers/Microsoft.ManagedIdentity/userAssignedIdentities/"
    prefix = "/subscriptions/" + required("AZURE_SUBSCRIPTION_ID") + "/resourceGroups/hhc-ai" + provider + "hhc-ai-caller-"
    expected = {f"ai-{k}-token": prefix + k for k in (PDF if pdf else CMS)}
    for slot in slots:
        if slot["name"] in expected and (slot.get("identity") or "").lower() != expected[slot["name"]].lower():
            raise ValueError("unapproved inference identity")
    identities = {v.lower() for v in [*expected.values(), resource_scope() + provider + "hhc-web-api-identity"]}
    if identity["type"] != "UserAssigned" or {v.lower() for v in identity["userAssignedIdentities"]} != identities:
        raise ValueError("unapproved runtime identity set")


if __name__ == "__main__":
    cfg = json.loads(FILE.read_text())
    args = sys.argv[1:]
    if args == ["--lint"]:
        validate(cfg, required=False)
    elif args == ["--release"]:
        validate(cfg)
    elif args == ["--predecessor"]:
        snapshot = json.load(sys.stdin)
        check_identity(cfg, snapshot["slots"], snapshot["identity"])
    elif args == ["--api-route"]:
        if not check_route(cfg, json.load(sys.stdin)):
            raise ValueError("missing private predecessor")
    elif args in (["--pdf-predecessor"], ["--pdf-recovery"]):
        snapshot = json.load(sys.stdin)
        data = snapshot["properties"]
        if check_route(cfg, data["template"]["containers"][0]["env"], True):
            check_identity(cfg, data["configuration"]["secrets"], snapshot["identity"], True)
        elif args == ["--pdf-predecessor"]:
            raise ValueError("missing private PDF predecessor")
        elif any(s["name"].startswith("ai-") or "openai" in s["name"] or "/secrets/hhc-ai-" in s.get("keyVaultUrl", "") for s in data["configuration"]["secrets"]):
            raise ValueError("stale inference catalog")
    elif args == ["--verify-api"]:
        verify_api(cfg, json.load(sys.stdin), os.environ)
    else:
        raise SystemExit(2)
