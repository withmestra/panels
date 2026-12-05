# Security

This library opens serial ports and network connections to real equipment, so security reports matter.

## Reporting a problem

Use GitHub's private vulnerability reporting (the "Report a vulnerability" button under this repository's Security tab), or email **security@withmestra.com**. Please do not open a public issue for a security problem.

Include what you found, how to reproduce it, and the version (`mestra-panels version`). A profile file or a short Go program that shows the problem is the most useful thing you can send.

We will reply within a few working days, and tell you when it is fixed.

## What counts

Anything that lets a profile, a panel's reply or a configuration go beyond its limits, for example:

- a profile that runs code, reads or writes a file, or reaches an address or port it should not;
- a way past the private-address, local-network or port checks;
- a reply that makes the tool read or wait without limit, or use unbounded memory;
- a profile that passes the checks but makes the engine fail or hang.

## Supported versions

The latest release is supported.
