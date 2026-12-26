// ORIGIN is a Cloudflare VPC Service bound to the single private HTTP port.
// A separate exact /eft route may coexist with a non-game website.
export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    if (url.hostname !== env.PORTAL_HOST) {
      if (!['/eft', '/eft/'].includes(url.pathname) || !['GET', 'HEAD'].includes(request.method)) {
        return new Response(null, {status: 404});
      }
      return Response.redirect(`https://${env.PORTAL_HOST}/`, 302);
    }
    if (url.protocol !== 'https:') {
      if (request.method !== 'GET' && request.method !== 'HEAD') return new Response(null, {status: 400});
      url.protocol = 'https:';
      return Response.redirect(url, 308);
    }
    // Keep Host and Origin intact for Go's CrossOriginProtection. Forward the
    // original transport, not the HTTP hop from cloudflared to the LAN service.
    url.protocol = 'http:';
    const forwarded = new Request(url, request);
    forwarded.headers.set('X-Forwarded-Proto', 'https');
    forwarded.headers.delete('X-Forwarded-For');
    try {
      return await env.ORIGIN.fetch(forwarded, {redirect: 'manual'});
    } catch {
      return new Response('Нет связи со Штабом. Попробуйте ещё раз через минуту.', {
        status: 503, headers: {'Cache-Control': 'no-store', 'Retry-After': '60'}
      });
    }
  }
};
