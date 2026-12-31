import type { Hyperspanner } from "hyperspanner";

export default function dusk(app: Hyperspanner) {
  app.addTheme({
    name: "Dusk",
    colors: {
      canvas: "light-dark(#fdf8f1, #221c26)",
      side: "light-dark(#f1e6d8, #19141d)",
      raised: "light-dark(#f7eee2, #2e2633)",
      line: "light-dark(#dfcfbb, #453a4c)",
      petrol: "light-dark(#a03c1c, #f0a273)",
      "on-petrol": "light-dark(#ffffff, #2b150a)",
    },
  });
}
