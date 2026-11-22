export class QueueWorker {
  start(everyMs) {
    this.timer = setInterval(() => void this.drain(), everyMs); // expect-finding
    this.reporter = window.setInterval(() => this.report().catch(console.error), everyMs); // expect-finding
  }

  async drain() {}

  async report() {}
}
