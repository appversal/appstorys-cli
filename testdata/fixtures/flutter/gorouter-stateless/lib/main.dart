import 'package:flutter/material.dart';
import 'package:go_router/go_router.dart';
import 'package:appstorys_sdk_3_0/appstorys.dart';
import 'package:shop_app/screens/cart.dart';
import 'package:shop_app/screens/catalog.dart';
import 'package:shop_app/screens/login.dart';

void main() {
  AppStorys.initialize(const String.fromEnvironment('APPSTORYS_API_TOKEN'));
  runApp(const MyApp());
}

GoRouter router() {
  return GoRouter(
    initialLocation: '/login',
    routes: [
      GoRoute(
        path: '/login',
        builder: (context, state) => const MyLogin(),
      ),
      GoRoute(
        path: '/catalog',
        builder: (context, state) => const MyCatalog(),
        routes: [
          GoRoute(
            path: 'cart',
            builder: (context, state) => const MyCart(),
          ),
        ],
      ),
    ],
  );
}

class MyApp extends StatelessWidget {
  const MyApp({super.key});

  @override
  Widget build(BuildContext context) {
    return MaterialApp.router(routerConfig: router());
  }
}
