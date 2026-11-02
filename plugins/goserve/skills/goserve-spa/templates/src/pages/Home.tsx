export function Home() {
  return (
    <section>
      <h1>__APP_NAME__</h1>
      <p>
        Served by goserve: this page comes from the gateway, and every call under <code>/api</code> is forwarded
        by it to the services of the stack.
      </p>
    </section>
  );
}
