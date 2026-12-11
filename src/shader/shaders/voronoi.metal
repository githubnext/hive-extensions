// Iridescent voronoi: drifting cells coloured like thin film, glowing seams, a lens that follows the pointer.
// speed: drift · scale: cell density · hue: film tint · distortion: lens and wobble.
float4 mainImage(float2 fragCoord, constant ShaderUniforms& u) {
    float2 uv = (fragCoord - 0.5 * u.iResolution) / u.iResolution.y;
    float t = u.iTime * 0.5 * u.speed;
    float2 m = (u.iMouse.xy - 0.5 * u.iResolution) / u.iResolution.y;
    float2 dm = uv - m;
    uv += dm * u.distortion * 0.35 * exp(-4.0 * dot(dm, dm));
    uv += u.distortion * 0.05 * float2(sin(uv.y * 6.0 + t), cos(uv.x * 6.0 - t));

    float2 p = uv * 4.0 * u.scale;
    float2 ip = floor(p);
    float2 fp = fract(p);
    float f1 = 8.0;
    float f2 = 8.0;
    float2 cell = float2(0.0);
    for (int y = -1; y <= 1; y++) {
        for (int x = -1; x <= 1; x++) {
            float2 g = float2(float(x), float(y));
            float2 o = 0.5 + 0.45 * sin(t + 6.2831 * hash22(ip + g));
            float d = length(g + o - fp);
            if (d < f1) { f2 = f1; f1 = d; cell = ip + g; }
            else if (d < f2) { f2 = d; }
        }
    }
    float edge = f2 - f1;
    float h = hash21(cell);

    float film = 2.0 * h + 1.5 * f1 + 0.3 * sin(t + 6.2831 * h);
    float3 col = 0.5 + 0.5 * cos(6.2831 * (film + u.hue + float3(0.0, 0.33, 0.67)));
    col *= 1.1 - 0.8 * f1;
    col *= 0.25 + 0.75 * smoothstep(0.0, 0.05, edge);
    col += 0.6 * hue2rgb(u.hue + h + 0.5) * exp(-30.0 * edge);
    col += 0.25 * pow(saturate(1.0 - f1), 8.0);
    col *= 1.0 - 0.3 * dot(uv, uv);
    return float4(col, 1.0);
}
