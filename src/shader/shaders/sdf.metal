// Raymarched SDF: a spinning torus with four orbiting spheres melted into it, lit with a fresnel rim.
// speed: motion · scale: zoom · hue: material colour · distortion: surface ripples · mouse: orbits the camera.
float smin(float a, float b, float k) {
    float h = saturate(0.5 + 0.5 * (b - a) / k);
    return mix(b, a, h) - k * h * (1.0 - h);
}

float scene(float3 p, float t, float ripple) {
    float3 q = p;
    q.xz = rot2(t * 0.5) * q.xz;
    q.xy = rot2(t * 0.3) * q.xy;
    float d = length(float2(length(q.xz) - 1.0, q.y)) - 0.28;
    for (int i = 0; i < 4; i++) {
        float fi = float(i);
        float3 c = 1.1 * float3(sin(t * 1.1 + fi * 1.7), 0.6 * cos(t * 0.9 + fi * 2.3), 0.8 * sin(t * 0.7 + fi * 0.9));
        d = smin(d, length(p - c) - 0.25, 0.35);
    }
    return d + ripple * 0.06 * sin(6.0 * p.x + t) * sin(6.0 * p.y + 1.3 * t) * sin(6.0 * p.z);
}

float3 normalAt(float3 p, float t, float ripple) {
    const float2 e = float2(1.0, -1.0) * 0.0008;
    return normalize(e.xyy * scene(p + e.xyy, t, ripple) + e.yyx * scene(p + e.yyx, t, ripple) +
                     e.yxy * scene(p + e.yxy, t, ripple) + e.xxx * scene(p + e.xxx, t, ripple));
}

float4 mainImage(float2 fragCoord, constant ShaderUniforms& u) {
    float2 uv = (fragCoord - 0.5 * u.iResolution) / u.iResolution.y;
    float t = u.iTime * u.speed;
    float2 m = u.iMouse.xy / max(u.iResolution, float2(1.0)) - 0.5;
    float yaw = m.x * 4.0 + 0.2 * t;
    float pitch = clamp(m.y * 2.0 + 0.3, -1.2, 1.2);
    float3 ro = float3(sin(yaw) * cos(pitch), sin(pitch), cos(yaw) * cos(pitch)) * (4.0 / u.scale);
    float3 fw = normalize(-ro);
    float3 rt = normalize(cross(fw, float3(0.0, 1.0, 0.0)));
    float3 up = cross(rt, fw);
    float3 rd = normalize(uv.x * rt + uv.y * up + 1.6 * fw);

    float d = 0.0;
    bool hit = false;
    for (int i = 0; i < 100; i++) {
        float h = scene(ro + rd * d, t, u.distortion);
        if (h < 0.001) { hit = true; break; }
        d += h * 0.8;
        if (d > 30.0) break;
    }

    float3 bg = mix(float3(0.02, 0.02, 0.05), 0.2 * hue2rgb(u.hue + 0.6), saturate(uv.y + 0.5));
    float3 col = bg;
    if (hit) {
        float3 p = ro + rd * d;
        float3 n = normalAt(p, t, u.distortion);
        float3 l = normalize(float3(0.6, 0.8, 0.4));
        float diff = saturate(dot(n, l));
        float spec = pow(saturate(dot(reflect(rd, n), l)), 32.0);
        float fres = pow(1.0 - saturate(dot(n, -rd)), 3.0);
        float3 base = hue2rgb(u.hue + 0.15 * dot(n, float3(1.0, 0.5, 0.2)) + 0.05 * t);
        col = base * (0.15 + 0.85 * diff) + spec + 0.8 * fres * hue2rgb(u.hue + 0.5 + fres);
        col *= 0.5 + 0.5 * saturate(scene(p + n * 0.15, t, u.distortion) / 0.15);
        col = mix(col, bg, 1.0 - exp(-0.01 * d * d));
    }
    return float4(pow(col, float3(0.4545)), 1.0);
}
