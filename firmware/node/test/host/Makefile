UNITY ?= $(IDF_PATH)/components/unity/unity/src
COMP := ../../components
CFLAGS := -std=c11 -D_DEFAULT_SOURCE -Wall -Wextra -Werror -O1 -g -fsanitize=address,undefined \
	-DUNITY_INCLUDE_DOUBLE -DUNITY_SUPPORT_64 \
	-I$(UNITY) -I$(COMP)/pzem/include -I$(COMP)/proto/include -I$(COMP)/guard/include
SRCS := test_main.c test_pzem.c test_proto.c test_guard.c \
	$(COMP)/pzem/pzem.c $(COMP)/proto/proto.c $(COMP)/guard/guard.c $(UNITY)/unity.c

build/host_tests: $(SRCS)
	mkdir -p build
	$(CC) $(CFLAGS) $(SRCS) -o $@ -lm

test: build/host_tests
	./build/host_tests

clean:
	rm -rf build

.PHONY: test clean
