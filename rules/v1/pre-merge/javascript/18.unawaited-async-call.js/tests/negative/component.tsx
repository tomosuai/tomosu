"use client";

// Runs in the browser: a dropped promise cannot end a server process.
export function StopButton({ id }: { id: string }) {
  return (
    <button
      onClick={() => {
        fetch(`https://api.example.com/jobs/${id}`, { method: "DELETE" });
      }}
    >
      Stop
    </button>
  );
}
