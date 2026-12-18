---
outline: deep
---

# Routing

[[toc]]

::: tip
Files in `pages/` become routes.
:::

::: danger STOP
Do not rename `index.md`.
:::

```ts{2,4}
export default {
  base: '/docs/',
  lang: 'en',
  title: 'Docs',
}
```

```js:line-numbers
console.log('hello')
```
