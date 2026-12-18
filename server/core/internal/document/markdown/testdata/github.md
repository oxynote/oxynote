# Release Radar

<p align="center">
  <a href="https://radar.example.com">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="docs/logo-dark.svg">
      <img src="docs/logo.svg" alt="Release Radar logo" width="120">
    </picture>
  </a>
</p>
<h3 align="center">Know when your dependencies <i>actually</i> change</h3>
<p align="center">
  <a href="https://github.com/acme/radar/actions"><img src="https://github.com/acme/radar/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <img src="https://img.shields.io/badge/license-MIT-blue" alt="License">
  <br>
  <a href="https://radar.example.com/docs"><b>Docs</b></a> · <a href="#install">Install</a>
</p>

[![CI](https://github.com/acme/radar/actions/workflows/ci.yml/badge.svg)](https://github.com/acme/radar/actions) ![License](https://img.shields.io/badge/license-MIT-blue)

Release Radar watches your dependencies and opens a pull request when one
ships a ~~breaking~~ new version.<br>
It runs on **Linux**, *macOS* and `Windows`.

> [!NOTE]
> Radar reads only public metadata.

> [!WARNING]
> Tokens with the `repo` scope can see private code.

## Install

1. Download the binary.
2. Put it on your `PATH`:
   ```sh
   install -m 755 radar /usr/local/bin/radar
   ```
3. Run `radar init`.

## Status

- [x] npm and PyPI
- [ ] Maven
  - [ ] Gradle plugins

| Ecosystem | Supported | Since |
|-----------|:---------:|------:|
| npm       | yes       | 1.0   |
| PyPI      | yes       | 1.2   |

<details>
<summary>Why not Dependabot?</summary>

Radar batches updates per week.
</details>

See the [docs](docs/README.md#config) or https://radar.example.com.
Thanks to everyone who helped[^1].

[^1]: Especially the early testers.
