// Offscreen D3D11 check: clear an RGBA8 target and read back one pixel.
#define COBJMACROS
#include <d3d11.h>
#include <stdio.h>
#include <string.h>

#define CHECK(call) do { HRESULT hr = (call); if (FAILED(hr)) { \
    fprintf(stderr, "%s: 0x%08lx\n", #call, (unsigned long)hr); return 1; \
} } while (0)

int main(void) {
    ID3D11Device *device;
    ID3D11DeviceContext *ctx;
    ID3D11Texture2D *target, *copy;
    ID3D11RenderTargetView *view;
    D3D11_MAPPED_SUBRESOURCE data;
    const float color[] = {1, 0, 1, 1};
    const unsigned char expected[] = {255, 0, 255, 255};
    D3D11_TEXTURE2D_DESC desc = {
        .Width = 8, .Height = 8, .MipLevels = 1, .ArraySize = 1,
        .Format = DXGI_FORMAT_R8G8B8A8_UNORM, .SampleDesc = {1, 0},
        .Usage = D3D11_USAGE_DEFAULT, .BindFlags = D3D11_BIND_RENDER_TARGET
    };
    CHECK(D3D11CreateDevice(NULL, D3D_DRIVER_TYPE_HARDWARE, NULL, 0, NULL, 0,
                            D3D11_SDK_VERSION, &device, NULL, &ctx));
    CHECK(ID3D11Device_CreateTexture2D(device, &desc, NULL, &target));
    CHECK(ID3D11Device_CreateRenderTargetView(device, (ID3D11Resource *)target, NULL, &view));
    ID3D11DeviceContext_ClearRenderTargetView(ctx, view, color);
    desc.Usage = D3D11_USAGE_STAGING;
    desc.BindFlags = 0;
    desc.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
    CHECK(ID3D11Device_CreateTexture2D(device, &desc, NULL, &copy));
    ID3D11DeviceContext_CopyResource(ctx, (ID3D11Resource *)copy, (ID3D11Resource *)target);
    CHECK(ID3D11DeviceContext_Map(ctx, (ID3D11Resource *)copy, 0, D3D11_MAP_READ, 0, &data));
    int ok = !memcmp(data.pData, expected, sizeof(expected));
    ID3D11DeviceContext_Unmap(ctx, (ID3D11Resource *)copy, 0);
    ID3D11Texture2D_Release(copy);
    ID3D11RenderTargetView_Release(view);
    ID3D11Texture2D_Release(target);
    ID3D11DeviceContext_Release(ctx);
    ID3D11Device_Release(device);
    if (!ok) return 2;
    puts("FELIX-BRIDGE-D3D11");
    return 0;
}
