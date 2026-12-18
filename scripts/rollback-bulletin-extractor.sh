#!/usr/bin/env bash
set -euo pipefail
[[ -n "${RESOURCE_GROUP:-}" ]] || exit 1
previous="${PREVIOUS_EXTRACTOR_IMAGE_REF:-}"
python3 scripts/deployment_config.py image-digest extractor "$previous" >/dev/null
: "${PREVIOUS_EXTRACTOR_SNAPSHOT:?}"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
# Restore the captured trigger and environment as well as its immutable image.
# Returning to Schedule with the old image must not leave the minute cron removed.
scope="$(python3 scripts/deployment_config.py scope)"
jq -e --arg image "$previous" --arg scope "${scope}/providers/Microsoft.App/jobs/hhc-web-bulletin-extractor" '
 select(((.id | ascii_downcase) == ($scope | ascii_downcase)))
 | select(.properties.configuration.triggerType == "Schedule" or .properties.configuration.triggerType == "Event")
 | select(all(.properties.configuration.secrets[]; (.value // "") == ""))
 | select(.properties.configuration.dapr == null and ((.properties.configuration.identitySettings // []) | length) == 0)
 | select(all(.properties.template.containers[]; .imageType == null or .imageType == "ContainerImage"))
 | ($scope | sub("/providers/Microsoft.App/jobs/hhc-web-bulletin-extractor$";"")) as $group
 | ($group + "/providers/Microsoft.ManagedIdentity/userAssignedIdentities/hhc-web-api-identity") as $api
 | (($group|split("/resourceGroups/")[0])+"/resourceGroups/hhc-ai-api/providers/Microsoft.ManagedIdentity/userAssignedIdentities/hhc-ai-api-caller-pdf") as $pdf
 | (any(.properties.configuration.secrets[]; .name=="ai-pdf-token" and ((.identity|ascii_downcase)==($pdf|ascii_downcase)))) as $private
 | select($private or all(.properties.template.containers[0].env[]; .name!="HHC_AI_PDF_TOKEN"))
 | select(.identity.type=="UserAssigned" and ((.identity.userAssignedIdentities|keys|map(ascii_downcase)|sort)==((if $private then [$api,$pdf] else [$api] end)|map(ascii_downcase)|sort)))
 | {identity:{type:.identity.type,userAssignedIdentities:(.identity.userAssignedIdentities|map_values({}))},properties:{configuration:(.properties.configuration | del(.dapr,.identitySettings)),template:.properties.template}}
 | .properties.template.containers |= map(del(.imageType))
 | .properties.configuration.scheduleTriggerConfig = (.properties.configuration.scheduleTriggerConfig // null)
 | .properties.configuration.eventTriggerConfig = (.properties.configuration.eventTriggerConfig // null)
 | .properties.template.containers[0].image = $image
' "$PREVIOUS_EXTRACTOR_SNAPSHOT" > "$work/payload.json"
enabled="$(jq -r '.properties.template.containers[0].env[] | select(.name=="BULLETIN_EXTRACTION_ENABLED") | .value' "$work/payload.json")"
[[ "$enabled" == true || "$enabled" == false ]] || exit 1
id="$(jq -r .id "$PREVIOUS_EXTRACTOR_SNAPSHOT")"
if [[ "${1:-}" == --route-only ]]; then
  # Keep the compatible consumer and its new schema, replace only route env.
  python3 scripts/deployment_config.py image-digest extractor "${EXTRACTOR_IMAGE_REF:?}" >/dev/null
  az containerapp job show -g "$RESOURCE_GROUP" -n hhc-web-bulletin-extractor --only-show-errors -o json > "$work/current.json"
  jq -e --slurpfile old "$work/payload.json" --arg image "$EXTRACTOR_IMAGE_REF" --arg id "$id" '
    def route: .name as $k | ["HHC_AI_URL","HHC_AI_PDF_TOKEN","AZURE_OPENAI_ENDPOINT","AZURE_OPENAI_API_KEY","AZURE_OPENAI_DEPLOYMENT","AZURE_OPENAI_RAI_POLICY"] | index($k)!=null;
    select(.id==$id and (.properties.template.containers|length)==1 and .properties.template.containers[0].image==$image)
    | .properties.configuration.secrets as $catalog
    | ($old[0].properties.template.containers[0].env|map(select(route))) as $prior
    | select(all($prior[]; .secretRef as $slot | $slot==null or any($catalog[]; .name==$slot)))
    | select(any($prior[]; .name=="HHC_AI_PDF_TOKEN" or .name=="AZURE_OPENAI_API_KEY"))
    # Keep current non-route values but recover the captured slot order so
    # the next ARM preview sees the same direct-to-shared transition.
    | ($old[0].properties.template.containers[0].env|map(.name)) as $order
    | select(($order|unique|length)==($order|length))
    | .properties.template.containers[0].env |= (
        map(select(route|not)) + $prior
        | sort_by(.name as $name | ($order|index($name)) // ($order|length))
      )
    | {properties:{template:(.properties.template|.containers |= map(del(.imageType)))}}
  ' "$work/current.json" > "$work/route.json"
  mv "$work/route.json" "$work/payload.json"
elif [[ $# != 0 ]]; then exit 1; fi
az rest --method PATCH --url "https://management.azure.com${id}?api-version=2025-01-01" --body "@$work/payload.json" --only-show-errors --output none
for attempt in {1..60}; do
 az containerapp job show -g "$RESOURCE_GROUP" -n hhc-web-bulletin-extractor --only-show-errors -o json > "$work/restored.json"
 state="$(jq -r .properties.provisioningState "$work/restored.json")"
 case "$state" in Succeeded) break ;; Failed|Canceled) exit 1 ;; esac
 sleep 10
done
[[ "$state" == Succeeded ]]
if [[ "${1:-}" == --route-only ]]; then
  jq -e --slurpfile target "$work/payload.json" '
    (.properties.template | .containers |= map(del(.imageType))) == $target[0].properties.template
  ' "$work/restored.json" >/dev/null
  echo 'Prior PDF route restored on compatible image'
  exit 0
fi
jq -e --slurpfile target "$work/payload.json" '
 select(.identity.type==$target[0].identity.type and ((.identity.userAssignedIdentities|keys|map(ascii_downcase)|sort)==($target[0].identity.userAssignedIdentities|keys|map(ascii_downcase)|sort))) |
 {configuration:(.properties.configuration | del(.dapr,.identitySettings)),
  template:(.properties.template | .containers |= map(del(.imageType)))}
 | .configuration.scheduleTriggerConfig = (.configuration.scheduleTriggerConfig // null)
 | .configuration.eventTriggerConfig = (.configuration.eventTriggerConfig // null)
 | . == $target[0].properties
' "$work/restored.json" >/dev/null
echo 'Extractor trigger, image and activation restored'
