---
id: S-244
title: "The Loud and Quiet settings of Routes, and direct messages in the Organization's settings and default rules, in the Terraform provider (BE)"
capability: C-33
kind: be
layer: L2
repository: muster-io/terraform-provider-muster
depends_on: [S-183, S-187, S-197]
covers: [C-36.FR-8, C-36.FR-10]
files_touched:
  - api/openapi.yaml
  - api/MUSTER_VERSION
  - internal/provider/version.go
  - internal/provider/version_test.go
  - internal/provider/route_common.go
  - internal/provider/resource_route.go
  - internal/provider/resource_route_test.go
  - internal/provider/resource_default_route_test.go
  - internal/provider/resource_organization.go
  - internal/provider/resource_organization_test.go
  - examples/resources/muster_route/resource.tf
  - examples/resources/muster_organization/resource.tf
  - templates/guides/upgrading-muster.md.tmpl
  - templates/guides/compatibility.md.tmpl
acceptance:
  - "[C-36.FR-8, C-36.FR-10] `muster_route` takes `policy.loud_events`, a set of the `MentionEvent` names checked at plan, and `policy.new_alerts_remove_ack`; the provider always sends both on create and update, taking a value that the configuration leaves out from the resource's `profile` through `listRouteProfiles`, so a `muster_route` created under `informational` without either reads `loud_events` `[new_alert_group]` and `new_alerts_remove_ack` false in `getRoute`, never the seven Loud events that a create without them takes from the Paging profile, and a second plan shows no change (`TestAccRoute_loudness`)."
  - "[C-36.FR-10] `muster_default_route` takes the same two attributes; it has no `profile`, so what its configuration leaves out keeps Muster's value, as S-187 says for its other attributes, and a configuration that sets them applies them and plans no change afterwards (`TestAccDefaultRoute_loudness`)."
  - "[C-36.FR-8] A name outside `MentionEvent` in `loud_events` is a diagnostic at plan, before any request; values that the configuration sets are sent as written; a changed `profile` changes only the values the configuration leaves out; an import takes the profile whose values the Route shares most, the two fields counted, so a Route created from the Informational profile through the API imports as `informational` and plans no change (`TestRouteLoudEventsValidation`, `TestAccRoute_loudnessProfile`, `TestAccRoute_import`)."
  - "[C-36.FR-10] After Muster is upgraded to the release that brings the fields, the first plan of a `muster_route` whose configuration leaves them out under `informational` shows the change from the seven Loud events that C-36.FR-10's migration gave the Route to `[new_alert_group]`, which the apply makes; the guide \"Upgrading Muster\" says so, and that a configuration that wants the loudness of L1 lists all seven (`TestAccRoute_loudnessUpgrade`, on a Route whose fields were set to the migration's values through the API; `make docs-check`)."
  - "[C-36.FR-8, C-36.FR-10] Against a Muster older than the release that brings the fields, a `muster_route` that sets `loud_events` or `new_alerts_remove_ack` fails on plan with a diagnostic that names Muster's version and the version they need, and one that leaves both out plans as before and sends neither; a development build warns and goes on (`TestFeatureVersions` against a stub `getSystemStatus`, `TestRouteLoudnessOldMuster` against a stub server)."
  - "[C-43.FR-23] `muster_organization` takes `direct_messages` (`organization.direct_messages`), optional and computed: set to false it applies, `getOrganization` reads it false and a second plan shows no change; left out, it keeps Muster's value; against a Muster without it, setting it fails on plan as the Route fields do (`TestAccOrganization_directMessages`, `TestFeatureVersions`)."
  - "[C-43.FR-3] An action of the kind `direct_message` in the default `notification_rules` of `muster_organization` fails at plan with a diagnostic at the action that a direct message names a person's own Account link, which the Organization has none of; for a value unknown at plan, Muster's `422` `direct_message_not_allowed` becomes a diagnostic at the same action; a person's own rules stay out of the provider (`TestOrganizationDirectMessageAction`, `TestAccOrganization_directMessageRefused`)."
verify: "make ci testacc"
operator_attention: false
issue: null
---

# S-244. The Loud and Quiet settings of Routes, and direct messages in the Organization's settings and default rules, in the Terraform provider (BE)

## Scope

**IN**

- The re-pin of the provider's copy of the specification to the first `0.2.x` release of Muster that carries S-197
  (and, for the Organization part, the story of C-43 that adds `organization.direct_messages` and the action
  `direct_message` to the API), and the regenerated client.
- `policy.loud_events` and `policy.new_alerts_remove_ack` on `muster_route` and `muster_default_route`
  (`route_common.go` of S-187), always sent, so that a Route the provider creates never falls back to the values of
  the Paging profile (C-36.FR-8, FR-10).
- `direct_messages` on `muster_organization` (S-183), and the refusal at plan of a `direct_message` action in the
  Organization's default `notification_rules`.
- The minimum Muster version of each of the two parts, and the guide "Upgrading Muster" for the first plan after
  the upgrade.

**OUT**

- Muster's side: the settings, their profiles, the migration and the API (S-197); direct messages, their setting and
  their refusal (C-43, not yet decomposed into stories). This story changes nothing in Muster's repository.
- A person's own Notification rules, which stay out of the provider (C-33), and with them the action `direct_message`
  of a person's rules.
- Muster's documentation: the page on Loud and Quiet is S-201's.

## Contracts

- **Specification and client** (`api/openapi.yaml`, `api/MUSTER_VERSION`): `make spec-sync VERSION=<x.y.z>` with the
  first release of Muster that carries S-197 — and, once C-43 is decomposed, its story of `organization.direct_messages`
  — and `make generate`. The provider reads `listRouteProfiles` (`RouteProfile` with `loud_events` and
  `new_alerts_remove_ack`), reads and writes `loud_events` (an array of `MentionEvent`) and `new_alerts_remove_ack` of
  `RoutePolicy`, and `direct_messages` of `Organization` and `OrganizationInput`.
- **Versions** (`version.go`): the provider's minimum stays `0.2.0` (C-33.FR-4); a constant names the release that
  brings the Loud and Quiet settings of Routes, and another the release that brings direct messages, beside the other
  feature-version constants. A `muster_route` or `muster_default_route` that sets `loud_events` or
  `new_alerts_remove_ack`, and a `muster_organization` that sets `direct_messages`, fail on plan against an older
  Muster with "Muster {version} has no {Loud and Quiet settings of Routes|direct messages}; they need Muster {minimum}
  or later"; leaving them out plans as before, and against such a Muster the provider sends neither Route field. A
  version that cannot be compared, such as a development build, warns as C-33.AC-1 says and goes on.
- **Routes** (`route_common.go`, `resource_route.go`; C-36.FR-8, FR-10): `policy.loud_events`, a set of strings each
  one of the `MentionEvent` values of the generated client, checked at plan, and `policy.new_alerts_remove_ack`, a
  boolean, both optional and computed, on `muster_route` and `muster_default_route`. As for every policy field of
  S-187, the provider takes a value that the configuration of a `muster_route` leaves out from its `profile` through
  `listRouteProfiles`, on create and on every plan, and always sends both on create and update: a create without them
  takes the values of the Paging profile (C-36.FR-10), so a provider-created Informational Route gets
  `[new_alert_group]` and false, never all seven. An import's matching of a profile counts the two fields.
  `muster_default_route` has no `profile`: what its configuration leaves out keeps Muster's value, as S-187 says for
  its other attributes. Because the
  migration of C-36.FR-10 gives every existing Route all seven Loud events, the first plan after Muster is upgraded
  shows, for a Route whose configuration leaves the fields out under `informational`, the change to the profile's
  value; that is the provider's rule, not drift, and the guide says so.
- **Organization** (`resource_organization.go`; C-43.FR-3, FR-23): `direct_messages`, optional and computed, as every
  field of S-183. The default `notification_rules` (`normal` and `important`) refuse an action of the kind
  `direct_message` at plan, with a diagnostic at the action: "A direct message names a person's own Account link; the
  Organization's default rules cannot hold it." Muster's `422` `direct_message_not_allowed` at that action is the
  fallback for a value unknown at plan, a diagnostic through `resourcekit` (S-182).
- **Guides** (`templates/guides/*.md.tmpl`, rendered by tfplugindocs into `docs/guides/`, which is generated and never
  listed; S-188): a new guide "Upgrading Muster" (`upgrading-muster.md.tmpl`) has a section for the release that brings
  the Loud and Quiet settings — the first plan, its cause, and that a configuration that wants the loudness of L1 lists
  all seven events — and "Compatibility" names the Muster version of each of the two parts.
- **Examples**: `examples/resources/muster_route/resource.tf` gains `loud_events` and `new_alerts_remove_ack` under the
  Informational profile; `examples/resources/muster_organization/resource.tf` gains `direct_messages`; tfplugindocs
  regenerates the pages.

## Steps

1. Re-pin the specification and regenerate the client. Check: `make spec-check`, `make generate-check`.
2. Write the version constants and their check. Check: `TestFeatureVersions`.
3. Add the two Route fields with the profile rule, the check at plan and the import. Check:
   `TestRouteLoudEventsValidation`, `TestRouteLoudnessOldMuster` and the acceptance tests `TestAccRoute_loudness*`,
   `TestAccDefaultRoute_loudness`, `TestAccRoute_import`.
4. Write the guide "Upgrading Muster", the compatibility rows and the examples. Check: `make docs-check`.
5. Once a release of Muster carries the C-43 story, add `direct_messages` and the refusal of the action. Check:
   `TestOrganizationDirectMessageAction`, `TestAccOrganization_directMessage*`; `make ci testacc` on the four CLI
   versions.

## Verification

In a clone of the provider, with `eval "$(test/muster-dev.sh up)"` on the image of the re-pin and the provider
installed as in S-182:

```sh
A=(-H "Authorization: Bearer $MUSTER_TOKEN"); API=$MUSTER_ENDPOINT/api/v1
cd examples/resources/muster_route
terraform init > /dev/null && terraform apply -auto-approve > /dev/null
R=$(terraform show -json | jq -r '.values.root_module.resources[] | select(.type == "muster_route") | .values.id')
curl -s "${A[@]}" $API/routes/$R | jq -c '.policy | {loud_events, new_alerts_remove_ack}'
# {"loud_events":["new_alert_group"],"new_alerts_remove_ack":false}      (informational, the fields left out)
terraform plan -detailed-exitcode > /dev/null; echo "exit=$?"                                         # exit=0
# the Route as C-36.FR-10's migration leaves it: all seven Loud events
E=$(curl -s "${A[@]}" $API/routes/$R | jq -r .etag)
curl -s -o /dev/null "${A[@]}" -H 'Content-Type: application/json' -H "If-Match: $E" -X PUT \
  -d "$(curl -s "${A[@]}" $API/routes/$R | jq -c '{name, matchers, group_key, policy: (.policy | .loud_events = ["new_alert_group","new_alerts","reopen","ack_timeout","snooze_ended","rise_to_urgent","storm_started"])}')" $API/routes/$R
terraform plan -no-color | grep -c 'loud_events'                                                      # 1: back to the profile's value
terraform apply -auto-approve > /dev/null
curl -s "${A[@]}" $API/routes/$R | jq -c '.policy.loud_events'                                       # ["new_alert_group"]
cd ../muster_organization
terraform init > /dev/null && terraform apply -auto-approve > /dev/null
curl -s "${A[@]}" $API/organization | jq -c '{direct_messages}'                                      # {"direct_messages":false}
```

A configuration with `{ kind = "direct_message" }` in the Organization's `important` rules fails `terraform plan` with
the diagnostic of the Contracts. The pull request carries this output and the acceptance run on the four CLI versions.

## Open questions

1. **The Organization part waits for C-43 (blocking that part only).** C-43 is not decomposed into stories yet, so no
   release of Muster carries `organization.direct_messages` or the action `direct_message`, and the re-pin cannot name
   them. The pull request that decomposes C-43 adds to this story's `depends_on` the story of C-43 that adds both to
   the API, and `C-43.FR-3` and `C-43.FR-23` to its `covers` and to coverage.md. Until then the story is worked for its
   Route part only if the maintainer splits it. Recommended: keep one story and wait, since the provider releases both
   parts in one minor version.

## Notes

- Suggested commit: `feat: manage the loud and quiet settings of routes and the direct messages of the organization`.
- The maintainer added this story to C-33 (journal D768): C-36.FR-10 makes a create without the two fields take the
  Paging profile's values, and S-187's provider creates Routes under `informational` by default, so without it every
  Route the provider creates would be as loud as L1.
- Implementation starts after the release of Muster that carries S-197 and, for the Organization part, the story of
  C-43 (Open question 1), whose version the re-pin names; the provider releases it as a minor version of its own `0.x`
  (S-188).
- The two acceptance statements of the Organization part name `C-43.FR-23` and `C-43.FR-3`, which are not yet in
  `covers`: the decomposition of C-43 adds them there and to coverage.md, as Open question 1 says; C-43 has no section
  in coverage.md until then.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-36.FR-8 | partial | the provider reads the two settings of the profiles and fills a left-out value from them; with S-197 complete |
| C-36.FR-10 | partial | the provider sends both on every create and update, so its Routes never fall back to the Paging profile's values, and its upgrade guide names the first plan after the migration; with S-197 and S-201 complete |
