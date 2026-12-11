// Reactive rings: two interfering ripple sources, one under the pointer (or wandering until it moves).
// speed: ripple rate · scale: ring density · hue: colour · distortion: wobble around the source.
float4 mainImage(float2 fragCoord, constant ShaderUniforms& u) {
    float2 res = u.iResolution;
    float2 uv = (fragCoord - 0.5 * res) / res.y;
    float t = u.iTime * u.speed;
    float2 wander = float2(0.25 * sin(t * 0.7), 0.2 * cos(t * 0.5));
    float2 a = any(u.iMouse.xy > float2(0.0)) ? (u.iMouse.xy - 0.5 * res) / res.y : wander;
    float2 b = -0.6 * a + 0.15 * float2(cos(t * 0.3), sin(t * 0.4));

    float da = length(uv - a);
    float db = length(uv - b);
    da += u.distortion * 0.03 * sin(6.0 * atan2(uv.y - a.y, uv.x - a.x) + 2.0 * t);
    float freq = 28.0 * u.scale;
    float wa = sin(da * freq - 4.0 * t);
    float wb = sin(db * freq * 0.8 - 3.0 * t);

    float3 col = float3(0.0);
    col += hue2rgb(u.hue + 0.5 * da - 0.05 * t) * (0.03 / (abs(wa) + 0.03)) * exp(-1.6 * da);
    col += hue2rgb(u.hue + 0.5 + 0.5 * db + 0.05 * t) * (0.03 / (abs(wb) + 0.03)) * exp(-1.6 * db);
    col += 0.25 * smoothstep(0.5, 2.0, wa + wb) * hue2rgb(u.hue + 0.25);
    col += 0.6 * exp(-40.0 * da * da);
    col = 1.0 - exp(-1.2 * col);
    return float4(col, 1.0);
}
