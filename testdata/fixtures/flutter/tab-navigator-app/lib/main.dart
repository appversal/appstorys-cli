import 'package:flutter/material.dart';
import 'package:appstorys_sdk_3_0/appstorys.dart';

import 'package:tab_navigator_app/screens/catalog.dart';
import 'package:tab_navigator_app/screens/login.dart';
import 'package:tab_navigator_app/widgets/tab_navigator.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  AppStorys.initialize(const String.fromEnvironment('APPSTORYS_API_TOKEN'));
  runApp(const MyApp());
}

class MyApp extends StatelessWidget {
  const MyApp({super.key});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      routes: {
        '/login': (context) => const MyLogin(),
        '/catalog': (context) => const MyCatalog(),
      },
      home: HomeTabs(),
    );
  }
}

class HomeTabs extends StatefulWidget {
  const HomeTabs({super.key});

  @override
  State<HomeTabs> createState() => _HomeTabsState();
}

class _HomeTabsState extends State<HomeTabs> {
  final _loginKey = GlobalKey<NavigatorState>();
  final _catalogKey = GlobalKey<NavigatorState>();
  int _currentTab = 0;

  @override
  Widget build(BuildContext context) {
    return IndexedStack(
      index: _currentTab,
      children: [
        TabNavigator(navigatorKey: _loginKey, root: const MyLogin()),
        TabNavigator(navigatorKey: _catalogKey, root: const MyCatalog()),
      ],
    );
  }
}
