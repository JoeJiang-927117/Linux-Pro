#include <stdio.h>

int main(void) {
#if defined(__i386__)
    puts("FELIX-BRIDGE-x86");
#elif defined(__x86_64__)
    puts("FELIX-BRIDGE-x64");
#else
#error Build the probes for Windows x86 and x64
#endif
    return 0;
}
