"use client";
import { useEffect, useState } from "react";

// Runs in the browser: a slow answer leaves a spinner, not a stuck server worker.
export function Basket() {
  const [items, setItems] = useState<string[]>([]);
  useEffect(() => {
    fetch("https://shop.example.com/basket").then((r) => r.json()).then(setItems);
  }, []);
  return <ul>{items.map((i) => <li key={i}>{i}</li>)}</ul>;
}
