// Domain-warp plasma: fractal noise fed back into itself twice (after Inigo Quilez's "warp").
// speed: flow rate · scale: zoom · hue: palette shift · distortion: warp strength · mouse: drags the field.
float4 mainImage(float2 fragCoord, constant ShaderUniforms& u) {
    float2 uv = (fragCoord - 0.5 * u.iResolution) / u.iResolution.y;
    float t = u.iTime * 0.15 * u.speed;
    float2 m = u.iMouse.xy / max(u.iResolution, float2(1.0)) - 0.5;
    float2 p = uv * 2.2 * u.scale + m * 0.8;
    float w = 4.0 * u.distortion;

    float2 q = float2(fbm(p + t), fbm(p + float2(5.2, 1.3) - t));
    float2 r = float2(fbm(p + w * q + float2(1.7, 9.2) + 0.7 * t),
                      fbm(p + w * q + float2(8.3, 2.8) - 0.6 * t));
    float f = fbm(p + w * r);

    float3 col = palette(f + 0.5 * length(q) + u.hue,
                         float3(0.5), float3(0.5), float3(1.0), float3(0.0, 0.10, 0.20));
    col = mix(col, float3(0.05, 0.0, 0.15), saturate(dot(r, r) * 0.4));
    col *= 0.6 + 0.8 * f * f;
    col += 0.25 * hue2rgb(u.hue + length(r)) * smoothstep(0.55, 0.95, f);
    col *= 1.0 - 0.35 * dot(uv, uv);
    return float4(col, 1.0);
}
