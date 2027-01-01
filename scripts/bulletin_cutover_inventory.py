"""Complete, bounded ARM inventory for bulletin release evidence."""
import re
from urllib.parse import urlsplit
from deployment_config import required

NAME = re.compile(r"^[a-zA-Z0-9_-]+$")

def resource_path(group, kind, name):
    if not NAME.fullmatch(group) or not NAME.fullmatch(name):
        raise ValueError("invalid bulletin inventory resource")
    return f"/subscriptions/{required('AZURE_SUBSCRIPTION_ID')}/resourceGroups/{group}/providers/Microsoft.App/{kind}/{name}"


class DuplicateIdentity(ValueError):
    pass


def arm_rows(path, query):
    try:
        return _arm_rows(path, query)
    except DuplicateIdentity:
        if not path.endswith("/executions"):
            raise
        # A new execution can shift page boundaries. Discard the entire scan.
        return _arm_rows(path, query)


def _arm_rows(path, query):
    url = "https://management.azure.com" + path + "?api-version=2025-01-01"
    seen, rows = set(), []
    while url:
        parsed = urlsplit(url)
        if (parsed.scheme != "https" or parsed.netloc != "management.azure.com"
                or parsed.path.lower() != path.lower() or parsed.fragment or url in seen or len(seen) >= 1000):
            raise ValueError("invalid or cyclic bulletin inventory page")
        seen.add(url)
        page = query("rest", "--method", "get", "--url", url)
        if not isinstance(page, dict) or not isinstance(page.get("value"), list):
            raise ValueError("bulletin ARM inventory page unavailable")
        rows.extend(page["value"])
        if len(rows) > 1000:
            raise ValueError("bulletin inventory exceeds capture bounds")
        url = page.get("nextLink")
        if url is not None and (not isinstance(url, str) or not url):
            raise ValueError("invalid bulletin inventory continuation")
    names = [row.get("name") for row in rows if isinstance(row, dict)]
    if len(names) != len(rows) or any(not isinstance(name, str) or not NAME.fullmatch(name) for name in names):
        raise ValueError("bulletin inventory identity missing or duplicated")
    if len(set(names)) != len(names):
        raise DuplicateIdentity("bulletin inventory identity missing or duplicated")
    return rows


def template_images(properties):
    containers = properties.get("template", {}).get("containers")
    if not isinstance(containers, list) or any(not isinstance(c, dict) for c in containers):
        return None
    return [c.get("image") for c in containers]


def runtime_release(properties):
    containers = properties.get("template", {}).get("containers")
    if not isinstance(containers, list) or len(containers) != 1:
        return None
    values = [entry.get("value") for entry in containers[0].get("env", []) if entry.get("name") == "RELEASE" and not entry.get("secretRef")]
    return values[0] if len(values) == 1 else None
