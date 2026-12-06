---
title: "Install the CLI"
weight: 20
---

## Before you begin

You need a {{< glossary_tooltip text="cluster"
term_id="cluster" >}} running version {{< param "version" >}} or later.

{{< note >}}
The CLI talks to one cluster at a time.
{{< /note >}}

{{% hint warning %}}
**Back up your config** before you upgrade.
{{% /hint %}}

{{% alert title="Heads up" color="info" %}}
Old flags are removed in the next release.
{{% /alert %}}

## Install

{{< tabs name="install" >}}
{{% tab name="Linux" %}}
```bash
curl -LO https://example.com/acme
```
{{% /tab %}}
{{% tab name="macOS" %}}
```bash
brew install acme
```
{{% /tab %}}
{{< /tabs >}}

{{% details "Why is the binary so large?" %}}
It bundles every plugin.
{{% /details %}}

{{< cards >}}
  {{< card link="/docs/config" title="Configure" >}}
  {{< card link="/docs/upgrade" title="Upgrade" >}}
{{< /cards >}}

{{< comment >}}
Rewrite this page once v2 ships.
{{< /comment >}}

```go-html-template
{{</* note */>}}
Shortcodes in code stay as written.
{{</* /note */>}}
```

See [Configure]({{< ref "/docs/config" >}}) and [Upgrade]({{< relref "upgrade.md#rollback" >}}).
